package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/duke-git/lancet/v2/retry"
	"github.com/duke-git/lancet/v2/slice"
	"github.com/gabriel-vasile/mimetype"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/krau/SaveAny-Bot/client/worker"
	"github.com/krau/SaveAny-Bot/common/utils/dlutil"
	"github.com/krau/SaveAny-Bot/common/utils/fsutil"
	"github.com/krau/SaveAny-Bot/common/utils/rpclimit"
	"github.com/krau/SaveAny-Bot/common/utils/tgutil"
	"github.com/krau/SaveAny-Bot/config"
	storconfig "github.com/krau/SaveAny-Bot/config/storage"
	"github.com/krau/SaveAny-Bot/database"
	"github.com/krau/SaveAny-Bot/pkg/consts/tglimit"
	"github.com/krau/SaveAny-Bot/pkg/enums/ctxkey"
	storenum "github.com/krau/SaveAny-Bot/pkg/enums/storage"
	"github.com/krau/SaveAny-Bot/pkg/storagetypes"
	"github.com/krau/mygotg/ext"
	"github.com/rs/xid"
	"golang.org/x/time/rate"
)

const (
	// https://core.telegram.org/api/config#upload-max-fileparts-default
	DefaultSplitSize         = 4000 * 524288 // 4000 * 512 KB
	MaxUploadFileSize        = 4000 * 524288 // 4000 * 512 KB
	PremiumMaxUploadFileSize = 8000 * 524288 // 8000 * 512 KB
)

type Telegram struct {
	config  storconfig.TelegramStorageConfig
	limiter *rate.Limiter
	// storageID is the database ID this instance was initialized with. Ledger
	// rows are scoped by it, so it is bound once at Init instead of being
	// re-resolved from the current config name.
	storageID uint
}

type preparedMedia struct {
	peer     tg.InputPeerClass
	uploader *uploader.Uploader
	media    message.MultiMediaOption
}

type batchMediaItem struct {
	item          storagetypes.BatchItem
	index         int
	chatID        int64
	albumEligible bool
	useSingleSave bool
}

type primaryUploadContextKey struct{}

func (t *Telegram) Init(ctx context.Context, cfg storconfig.StorageConfig) error {
	telegramConfig, ok := cfg.(*storconfig.TelegramStorageConfig)
	if !ok {
		return fmt.Errorf("failed to cast telegram config")
	}
	if err := telegramConfig.Validate(); err != nil {
		return err
	}
	t.config = *telegramConfig
	t.storageID = telegramConfig.GetID()
	if t.config.RateLimit <= 0 || t.config.RateBurst <= 0 {
		t.config.RateLimit = 2
		t.config.RateBurst = 1
	}
	t.limiter = rate.NewLimiter(rate.Every(time.Duration(t.config.RateLimit)*time.Second), t.config.RateBurst)
	return nil
}

func (t *Telegram) Type() storenum.StorageType {
	return storenum.Telegram
}

func (t *Telegram) Name() string {
	return t.config.Name
}

// Exists consults the ledger of files this bot has saved through this
// storage: Telegram offers no way to ask whether a file already exists in a
// chat, so this bookkeeping is the only conflict signal for the backend.
// Files saved before the ledger existed, or placed into the chat by hand,
// are invisible to it.
func (t *Telegram) Exists(ctx context.Context, storagePath string) (bool, error) {
	id := t.dbID()
	if id == 0 {
		return false, fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	return database.TelegramSavedExists(ctx, id, path.Clean(storagePath))
}

// dbID resolves this storage's database ID for ledger bookkeeping. The ID is
// bound at Init; the config lookup only covers an instance built before that
// binding existed. 0 means unresolved.
func (t *Telegram) dbID() uint {
	if t.storageID > 0 {
		return t.storageID
	}
	if cfg := config.C().GetStorageByName(t.config.Name); cfg != nil {
		return cfg.GetID()
	}
	return 0
}

// maxPathClaims bounds how many conflicting names a single save probes before
// giving up, mirroring the other backends' unique-path attempts.
const maxPathClaims = 100

// claimPath reserves a ledger slot for storagePath and returns the path this
// save owns. A path another save already claimed (or an earlier run that left
// its row behind) is retried with a numeric suffix, so two saves can never
// write the same chat slot: the unique index picks the winner.
func (t *Telegram) claimPath(ctx context.Context, storagePath string) (string, error) {
	id := t.dbID()
	if id == 0 {
		return "", fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	requested := path.Clean(storagePath)
	candidate := requested
	for attempt := 0; attempt <= maxPathClaims; attempt++ {
		err := database.ClaimTelegramSaved(ctx, id, candidate)
		switch {
		case err == nil:
			return candidate, nil
		case !errors.Is(err, database.ErrTelegramSavedConflict):
			return "", err
		}
		candidate = claimCandidate(requested, attempt+1)
	}
	return "", fmt.Errorf("telegram storage: no free path for %s after %d attempts", requested, maxPathClaims)
}

// claimCandidate appends a numeric suffix before the extension, keeping any
// chat prefix so the destination of the save does not change.
func claimCandidate(requested string, attempt int) string {
	ext := path.Ext(requested)
	return fmt.Sprintf("%s_%d%s", strings.TrimSuffix(requested, ext), attempt, ext)
}

// releaseClaim gives a path back after a save that never delivered it.
func (t *Telegram) releaseClaim(ctx context.Context, storagePath string) {
	id := t.dbID()
	if id == 0 || storagePath == "" {
		return
	}
	if err := database.ReleaseTelegramSaved(ctx, id, storagePath); err != nil {
		log.FromContext(ctx).Warnf("Failed to release telegram path claim for %s: %v", storagePath, err)
	}
}

// recordSaved indexes paths this storage saved outside the claim flow, such as
// a resend or an overwrite that intentionally reuses an existing path.
func (t *Telegram) recordSaved(ctx context.Context, paths ...string) error {
	id := t.dbID()
	if id == 0 {
		return fmt.Errorf("%w: telegram storage %s cannot resolve its database id", storagetypes.ErrStorageIDUnbound, t.config.Name)
	}
	return database.RecordTelegramSaved(ctx, id, paths...)
}

// overwriteRequested reports whether the save may replace an existing file,
// in which case no path claim is made and the requested path is kept.
func overwriteRequested(ctx context.Context) bool {
	overwrite, _ := ctx.Value(ctxkey.OverwriteExisting).(bool)
	return overwrite
}

// Test verifies that a Telegram client is available and can access the
// configured chat.
func (t *Telegram) Test(ctx context.Context) error {
	// Surface missing media tools at configuration time: uploads auto-split
	// oversized videos through ffmpeg/ffprobe, and in slim images (micro/
	// pico) their absence otherwise surfaces as an opaque mid-task failure.
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			log.FromContext(ctx).Warnf("%s not found: uploads larger than the Telegram single-file limit cannot be auto-split in this environment", tool)
		}
	}
	tctx := tgutil.ExtFromContext(ctx)
	if tctx == nil {
		return fmt.Errorf("telegram client is not available")
	}
	chatID := t.config.ChatID
	if chatID == 0 {
		return fmt.Errorf("telegram chat_id is required")
	}
	peer := ensureInputPeer(tctx, chatID)
	if peer == nil || peer.Zero() {
		return fmt.Errorf("telegram chat %d is not accessible", chatID)
	}
	plainID := constant.TDLibPeerID(chatID).ToPlain()
	switch peer.(type) {
	case *tg.InputPeerChannel:
		if _, err := tctx.GetChat(chatID); err != nil {
			return fmt.Errorf("telegram chat %d is not accessible: %w", chatID, err)
		}
	case *tg.InputPeerChat:
		if _, err := tctx.GetChat(plainID); err != nil {
			return fmt.Errorf("telegram chat %d is not accessible: %w", chatID, err)
		}
	case *tg.InputPeerUser:
		if _, err := tctx.GetUser(plainID); err != nil {
			return fmt.Errorf("telegram user %d is not accessible: %w", chatID, err)
		}
	}
	return nil
}

// WriteMetadataSidecar intentionally does nothing: Telegram storage consumes
// metadata during upload instead of sending a separate sidecar message.
func (t *Telegram) WriteMetadataSidecar(context.Context, string, []byte) error {
	return nil
}

func (t *Telegram) Save(ctx context.Context, r io.Reader, storagePath string) error {
	_, err := t.saveClaimed(ctx, r, storagePath, nil)
	return err
}

// SaveWithPath saves a file and returns the path Telegram stored it under,
// which differs from the requested path when that name was already taken.
func (t *Telegram) SaveWithPath(ctx context.Context, r io.Reader, storagePath string) (string, error) {
	return t.saveClaimed(ctx, r, storagePath, nil)
}

// SaveWithProgress saves a file while reporting Telegram-confirmed upload
// progress after each uploaded part, and returns the path it stored.
func (t *Telegram) SaveWithProgress(
	ctx context.Context,
	r io.Reader,
	storagePath string,
	onProgress func(uploaded, total int64),
) (string, error) {
	size := contentLength(ctx)
	return t.saveClaimed(ctx, r, storagePath, newUploadProgress(size, onProgress))
}

// saveClaimed claims the destination path before uploading and returns the
// path this save owns. A failed upload releases the claim, so a retry can take
// the same name again; a successful one leaves the ledger row as the record.
func (t *Telegram) saveClaimed(
	ctx context.Context,
	r io.Reader,
	storagePath string,
	progress *uploadProgress,
) (string, error) {
	overwrite := overwriteRequested(ctx)
	resolved := path.Clean(storagePath)
	if !overwrite {
		claimed, err := t.claimPath(ctx, storagePath)
		if err != nil {
			return "", err
		}
		resolved = claimed
	}
	if err := t.uploadReserved(ctx, r, resolved, progress); err != nil {
		if !overwrite {
			t.releaseClaim(ctx, resolved)
		}
		return "", err
	}
	if overwrite {
		// An overwrite reuses the requested path, which the claim flow did not
		// touch; record it so later conflict checks still see the file.
		if err := t.recordSaved(ctx, resolved); err != nil {
			log.FromContext(ctx).Warnf("Failed to record saved path %s: %v", resolved, err)
		}
	}
	return resolved, nil
}

func (t *Telegram) uploadReserved(ctx context.Context, r io.Reader, storagePath string, progress *uploadProgress) error {
	primary := tgutil.ExtFromContext(ctx)
	if primary == nil {
		return fmt.Errorf("failed to get telegram context")
	}
	fallback := primary
	if original, ok := ctx.Value(primaryUploadContextKey{}).(*ext.Context); ok && original != nil {
		fallback = original
	}
	tctx := t.uploadContext(primary, storagePath)
	uploadCtx := ctx
	if tctx != primary {
		uploadCtx = tgutil.ExtWithContext(ctx, tctx)
	}
	err := t.saveWithContext(uploadCtx, tctx, r, storagePath, progress)
	if err == nil || tctx == fallback || ctx.Err() != nil {
		return err
	}
	rs, ok := r.(io.ReadSeeker)
	if !ok {
		return err
	}
	if _, seekErr := rs.Seek(0, io.SeekStart); seekErr != nil {
		return err
	}
	if progress != nil {
		progress.reset(contentLength(ctx))
	}
	log.FromContext(ctx).Warnf("Helper upload failed, retrying with primary bot: %v", err)
	return t.saveWithContext(tgutil.ExtWithContext(ctx, fallback), fallback, r, storagePath, progress)
}

func (t *Telegram) saveWithContext(ctx context.Context, tctx *ext.Context, r io.Reader, storagePath string, progress *uploadProgress) error {
	storagePath = path.Clean(storagePath)
	captionOverride := t.captionOverride(ctx)
	size := contentLength(ctx)
	maxUploadSize := maxUploadFileSize(tctx)
	if t.skipsByPolicy(tctx, size) {
		if storagetypes.UploadRequired(ctx) {
			return fmt.Errorf("%w: %d bytes exceeds the Telegram limit of %d bytes (skip_large enabled)", storagetypes.ErrUploadSkipped, size, maxUploadSize)
		}
		log.FromContext(ctx).Warnf("Skipping file larger than Telegram limit (%d bytes): %d bytes", maxUploadSize, size)
		return storagetypes.ErrSkippedLarge
	}
	splitSize := t.splitSize(maxUploadSize)
	if size > splitSize {
		filename, chatID := t.target(tctx, storagePath)
		if filename == "" {
			if rs, ok := r.(io.ReadSeeker); ok {
				mtype, err := mimetype.DetectReader(rs)
				if err != nil {
					return fmt.Errorf("failed to detect mimetype: %w", err)
				}
				filename = xid.New().String() + mtype.Extension()
				if _, err := rs.Seek(0, io.SeekStart); err != nil {
					return fmt.Errorf("failed to seek reader: %w", err)
				}
			}
		}
		upler := t.newUploader(tctx, size, progress)
		peer := ensureInputPeer(tctx, chatID)
		if peer == nil || peer.Zero() {
			return fmt.Errorf("failed to get input peer for chat ID %d", chatID)
		}
		if err := t.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit failed: %w", err)
		}
		if t.config.SplitLargeVideo {
			rs, ok := r.(io.ReadSeeker)
			if ok {
				mtype, detectErr := mimetype.DetectReader(rs)
				if _, seekErr := rs.Seek(0, io.SeekStart); seekErr != nil {
					return fmt.Errorf("failed to seek large file after mimetype detection: %w", seekErr)
				}
				if detectErr != nil {
					log.FromContext(ctx).Warnf("Failed to detect large file type, falling back to ZIP split: %s", detectErr)
				} else if strings.HasPrefix(mtype.String(), "video/") {
					parts, cleanup, splitErr := createLosslessVideoParts(
						ctx,
						rs,
						filename,
						size,
						splitSize,
					)
					if splitErr != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						log.FromContext(ctx).Warnf("Lossless video split failed, falling back to ZIP split: %s", splitErr)
					} else {
						defer cleanup()
						log.FromContext(ctx).Infof("Uploading oversized video as %d lossless-playable parts", len(parts))
						for _, part := range parts {
							log.FromContext(ctx).Infof("Prepared lossless video part %s (%d bytes)", part.Name, part.Size)
						}
						err := t.uploadLosslessVideoParts(ctx, tctx, storagePath, parts, captionOverride, progress)
						if err == nil {
							// Several messages hold the parts, so the path has no
							// single message id: record it unmapped and keep every
							// mutating operation away from it.
							_, chatID := t.target(tctx, storagePath)
							t.recordDelivered(ctx, tctx, chatID, []string{storagePath}, nil, size)
						}
						return err
					}
					if _, seekErr := rs.Seek(0, io.SeekStart); seekErr != nil {
						return fmt.Errorf("failed to seek large video before ZIP fallback: %w", seekErr)
					}
				}
			}
		}
		err := t.splitUpload(ctx, tctx, r, filename, upler, peer, size, splitSize, progress)
		if err == nil {
			// A split upload is several messages for one logical path, so it is
			// recorded unmapped: deleting one part would leave the rest behind.
			_, chatID := t.target(tctx, storagePath)
			t.recordDelivered(ctx, tctx, chatID, []string{storagePath}, nil, size)
		}
		return err
	}

	if err := t.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("rate limit failed: %w", err)
	}
	prepared, err := t.prepareMedia(ctx, tctx, r, storagePath, size, captionOverride, progress)
	if err != nil {
		return err
	}
	updates, err := t.sendBuilder(tctx.Sender.
		WithUploader(prepared.uploader).
		To(prepared.peer)).
		Media(ctx, prepared.media)
	if err != nil {
		return err
	}
	_, chatID := t.target(tctx, storagePath)
	t.recordDelivered(ctx, tctx, chatID, []string{storagePath}, storagetypes.DeliveredMessageIDs(updates), size)
	return nil
}

// sendBuilder narrows a located request builder to the sender every send in
// this storage goes through, so a configured forum topic applies uniformly.
// A topic is addressed by replying to its root message.
func (t *Telegram) sendBuilder(rb *message.RequestBuilder) *message.Builder {
	if t.config.TopicID == 0 {
		return rb.CloneBuilder()
	}
	return rb.CloneBuilder().Reply(t.config.TopicID)
}

// uploadContext picks a helper that can resolve the target path with the same
// destination as the primary client. Helpers that cannot reach the chat are
// skipped, so an unusable helper never replaces the primary upload path.
func (t *Telegram) uploadContext(primary *ext.Context, storagePaths ...string) *ext.Context {
	if primary == nil {
		return nil
	}
	for _, helper := range worker.UploadExts() {
		if t.canUploadWith(primary, helper, storagePaths) {
			return helper
		}
	}
	return primary
}

func (t *Telegram) canUploadWith(primary, helper *ext.Context, storagePaths []string) bool {
	if helper == nil {
		return false
	}
	if len(storagePaths) == 0 {
		return true
	}
	for _, storagePath := range storagePaths {
		primaryName, primaryChatID := t.target(primary, path.Clean(storagePath))
		helperName, helperChatID := t.target(helper, path.Clean(storagePath))
		if primaryName != helperName || primaryChatID != helperChatID {
			return false
		}
		peer := ensureInputPeer(helper, helperChatID)
		if peer == nil || peer.Zero() {
			return false
		}
		// A helper bot cannot initiate a DM with a user who has not started it.
		if _, isUser := peer.(*tg.InputPeerUser); isUser {
			return false
		}
	}
	return true
}

func contentLength(ctx context.Context) int64 {
	if length := ctx.Value(ctxkey.ContentLength); length != nil {
		if size, ok := length.(int64); ok {
			return size
		}
	}
	return -1
}

func (t *Telegram) captionOverride(ctx context.Context) *string {
	if t.config.UseMetadataCaption {
		if caption, ok := metadataCaption(storagetypes.MessageMetadataFromContext(ctx)); ok {
			return &caption
		}
	}
	if caption, ok := storagetypes.SourceCaptionFromContext(ctx); ok {
		caption = truncateCaption(caption)
		return &caption
	}
	return nil
}

func (t *Telegram) albumCaption(item storagetypes.BatchItem) *string {
	if t.config.UseMetadataCaption {
		if text, ok := metadataCaption(item.MetadataJSON); ok {
			return &text
		}
	}
	if item.PreserveCaption {
		caption := truncateCaption(item.Caption)
		return &caption
	}
	return nil
}

func metadataCaption(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	var meta struct {
		Message struct {
			Text string `json:"text"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil || meta.Message.Text == "" {
		return "", false
	}
	return truncateCaption(meta.Message.Text), true
}

func maxUploadFileSize(tctx *ext.Context) int64 {
	if tctx != nil && tctx.Self != nil && !tctx.Self.GetBot() && tctx.Self.GetPremium() {
		return PremiumMaxUploadFileSize
	}
	return MaxUploadFileSize
}

// skipsByPolicy reports whether SkipLarge is on and size exceeds the
// account's upload limit: the storage drops the file instead of saving it.
// Only the account limit qualifies — a file between splitSize and the
// account limit still saves via single-path splitting.
func (t *Telegram) skipsByPolicy(tctx *ext.Context, size int64) bool {
	return t.config.SkipLarge && size > maxUploadFileSize(tctx)
}

func (t *Telegram) splitSize(maxUploadSize int64) int64 {
	splitSize := t.config.SplitSizeMB * 1024 * 1024
	if splitSize <= 0 {
		return maxUploadSize
	}
	return min(splitSize, maxUploadSize)
}

func (t *Telegram) target(tctx *ext.Context, storagePath string) (string, int64) {
	// 去除前导斜杠并分隔路径, 当 len(parts):
	// ==0, 存储到配置文件中的 chat_id, 随机文件名
	// ==1, 视作只有文件名, 存储到配置文件中的 chat_id
	// >=2, parts[0]: 视作要存储到的 chat_id, 最后一项为 filename
	parts := slice.Compact(strings.Split(strings.TrimPrefix(storagePath, "/"), "/"))
	filename := ""
	chatID := t.config.ChatID
	if len(parts) >= 1 {
		filename = parts[len(parts)-1]
	}
	if len(parts) >= 2 && isChatRef(parts[0]) {
		cid, err := tgutil.ParseChatID(tctx, parts[0])
		if err != nil {
			log.FromContext(tctx).Warnf("Failed to parse chat ID from path, using configured chat_id: %s", err)
			cid = chatID
		}
		chatID = cid
	}
	return filename, chatID
}

func isChatRef(value string) bool {
	if strings.HasPrefix(value, "@") {
		return len(value) > 1
	}
	if value == "" {
		return false
	}
	if _, err := strconv.ParseInt(value, 10, 64); err == nil {
		return true
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func (t *Telegram) newUploader(tctx *ext.Context, size int64, progress *uploadProgress) *uploader.Uploader {
	upler := uploader.NewUploader(rpclimit.WrapUploader(tctx.Raw)).
		WithPartSize(tglimit.MaxUploadPartSize).
		WithThreads(dlutil.BestThreads(size, config.C().Threads))
	if progress != nil {
		upler = upler.WithProgress(progress)
	}
	return upler
}

func mediaCaption(filename string, override *string) []message.StyledTextOption {
	if override == nil {
		return []message.StyledTextOption{styling.Plain(filename)}
	}
	caption := truncateCaption(*override)
	if caption == "" {
		return nil
	}
	return []message.StyledTextOption{styling.Plain(caption)}
}

// usableVideoMeta reports whether probed video metadata is fit for a
// documentAttributeVideo: zero duration or dimensions make Telegram reject
// the whole send.
func usableVideoMeta(info *VideoMetadata) bool {
	return info != nil && info.Duration > 0 && info.Width > 0 && info.Height > 0
}

func truncateCaption(value string) string {
	runes := []rune(value)
	if len(runes) > 1024 {
		runes = runes[:1024]
	}
	return string(runes)
}

func (t *Telegram) prepareMedia(
	ctx context.Context,
	tctx *ext.Context,
	r io.Reader,
	storagePath string,
	size int64,
	captionOverride *string,
	progress *uploadProgress,
) (*preparedMedia, error) {
	storagePath = path.Clean(storagePath)
	filename, chatID := t.target(tctx, storagePath)
	upler := t.newUploader(tctx, size, progress)
	peer := ensureInputPeer(tctx, chatID)
	if peer == nil || peer.Zero() {
		return nil, fmt.Errorf("failed to get input peer for chat ID %d", chatID)
	}

	rs, seekable := r.(io.ReadSeeker)
	var mtype *mimetype.MIME
	if seekable {
		var err error
		mtype, err = mimetype.DetectReader(rs)
		if err != nil {
			return nil, fmt.Errorf("failed to detect mimetype: %w", err)
		}
		if filename == "" {
			filename = xid.New().String() + mtype.Extension()
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("failed to seek reader: %w", err)
		}
	}

	var file tg.InputFileClass
	var err error
	if size <= 0 {
		file, err = upler.FromReader(ctx, filename, r)
	} else {
		file, err = upler.Upload(ctx, uploader.NewUpload(filename, r, size))
	}
	if err != nil {
		return nil, fmt.Errorf("failed to upload file to telegram: %w", err)
	}
	caption := mediaCaption(filename, captionOverride)
	forceFile := t.config.ForceFile
	if mtype != nil && strings.HasPrefix(mtype.String(), "image/") && size >= tglimit.MaxPhotoSize {
		forceFile = true
	}
	doc := message.UploadedDocument(file, caption...).
		Filename(filename).
		ForceFile(forceFile)
	if mtype != nil {
		doc = doc.MIME(mtype.String())
	}
	var media message.MultiMediaOption = doc
	if mtype != nil && rs != nil {
		switch mtypeStr := mtype.String(); {
		case strings.HasPrefix(mtypeStr, "video/"):
			media = doc.Video().SupportsStreaming()
			thumb, err := extractThumbFrame(rs)
			if err == nil {
				thumb, err := upler.FromBytes(ctx, "thumb.jpg", thumb)
				if err == nil {
					doc = doc.Thumb(thumb)
				}
			}
			rs.Seek(0, io.SeekStart)
			switch mtypeStr {
			case "video/mp4":
				info, err := getMP4Meta(rs)
				if err != nil || !usableVideoMeta(info) {
					// gomedia failed OR produced degenerate values (HEVC,
					// odd boxes, zero dimensions in tkhd): ffprobe reads the
					// actual streams and handles every container and codec.
					rs.Seek(0, io.SeekStart)
					if probe, perr := getVideoMetadata(rs); perr == nil {
						info, err = probe, nil
					}
				}
				if err == nil && usableVideoMeta(info) {
					media = doc.Video().
						Duration(time.Duration(info.Duration)*time.Second).
						Resolution(info.Width, info.Height).
						SupportsStreaming()
				}
			default:
				info, err := getVideoMetadata(rs)
				if err == nil && usableVideoMeta(info) {
					media = doc.Video().
						Duration(time.Duration(info.Duration)*time.Second).
						Resolution(info.Width, info.Height).
						SupportsStreaming()
				}
			}
		case strings.HasPrefix(mtypeStr, "audio/"):
			media = doc.Audio().Title(filename)
		case mtypeStr == "image/jpeg" || mtypeStr == "image/png":
			// Telegram's photo slot is jpeg-class: exotic stills (HEIC, AVIF,
			// TIFF...) sent as InputMediaUploadedPhoto fail with
			// PHOTO_EXT_INVALID — those must travel as documents.
			media = message.UploadedPhoto(file, caption...)
		}
	}
	return &preparedMedia{
		peer:     peer,
		uploader: upler,
		media:    media,
	}, nil
}

// SaveBatch preserves each source photo/video group as a Telegram album.
func (t *Telegram) SaveBatch(ctx context.Context, items []storagetypes.BatchItem) error {
	_, err := t.saveBatch(ctx, items, nil)
	return err
}

// SaveBatchWithProgress preserves source media groups while reporting native
// Telegram upload progress for each input item, and returns the path of every
// item in the order it was passed.
func (t *Telegram) SaveBatchWithProgress(
	ctx context.Context,
	items []storagetypes.BatchItem,
	onProgress func(index int, uploaded, total int64),
) ([]string, error) {
	return t.saveBatch(ctx, items, onProgress)
}

func (t *Telegram) saveBatch(
	ctx context.Context,
	items []storagetypes.BatchItem,
	onProgress func(index int, uploaded, total int64),
) ([]string, error) {
	primary := tgutil.ExtFromContext(ctx)
	if primary == nil {
		return nil, fmt.Errorf("failed to get telegram context")
	}
	ctx = context.WithValue(ctx, primaryUploadContextKey{}, primary)
	paths := make([]string, 0, len(items))
	for _, item := range items {
		paths = append(paths, item.StoragePath)
	}
	tctx := t.uploadContext(primary, paths...)
	if tctx != primary {
		ctx = tgutil.ExtWithContext(ctx, tctx)
	}

	inspected := make([]batchMediaItem, 0, len(items))
	for index, item := range items {
		mediaItem, err := t.inspectBatchItem(tctx, item)
		if err != nil {
			return nil, err
		}
		mediaItem.index = index
		inspected = append(inspected, mediaItem)
	}
	saved := make([]string, len(items))
	for _, group := range t.planMediaGroups(inspected) {
		paths, err := t.saveMediaGroup(ctx, tctx, group, onProgress)
		if err != nil {
			if tctx == primary || ctx.Err() != nil {
				return nil, err
			}
			for _, mediaItem := range group {
				if _, seekErr := mediaItem.item.Reader.Seek(0, io.SeekStart); seekErr != nil {
					return nil, err
				}
			}
			log.FromContext(ctx).Warnf("Helper batch upload failed, retrying group with primary bot: %v", err)
			ctx = tgutil.ExtWithContext(ctx, primary)
			tctx = primary
			paths, err = t.saveMediaGroup(ctx, tctx, group, onProgress)
			if err != nil {
				return nil, err
			}
		}
		for position, mediaItem := range group {
			if position < len(paths) && paths[position] != "" {
				saved[mediaItem.index] = paths[position]
			}
		}
	}
	return saved, nil
}

func (t *Telegram) inspectBatchItem(tctx *ext.Context, item storagetypes.BatchItem) (batchMediaItem, error) {
	_, chatID := t.target(tctx, path.Clean(item.StoragePath))
	result := batchMediaItem{item: item, chatID: chatID}
	maxUploadSize := maxUploadFileSize(tctx)
	if (t.config.SkipLarge && item.Size > maxUploadSize) ||
		item.Size > t.splitSize(maxUploadSize) {
		result.useSingleSave = true
		return result, nil
	}
	if _, err := item.Reader.Seek(0, io.SeekStart); err != nil {
		return result, fmt.Errorf("failed to seek batch item before mimetype detection: %w", err)
	}
	mtype, err := mimetype.DetectReader(item.Reader)
	if err != nil {
		return result, fmt.Errorf("failed to detect batch item mimetype: %w", err)
	}
	if _, err := item.Reader.Seek(0, io.SeekStart); err != nil {
		return result, fmt.Errorf("failed to seek batch item: %w", err)
	}
	mtypeStr := mtype.String()
	forceFile := t.config.ForceFile || strings.HasPrefix(mtypeStr, "image/") && item.Size >= tglimit.MaxPhotoSize
	// Same media-kind rule as prepareMedia: only jpeg-class stills may join
	// photo/video albums; other images travel as single documents.
	result.albumEligible = !forceFile && (strings.HasPrefix(mtypeStr, "video/") ||
		mtypeStr == "image/jpeg" || mtypeStr == "image/png")
	return result, nil
}

func batchGroupKey(item storagetypes.BatchItem, useMetadata bool) string {
	if useMetadata && item.MetadataGroupKey != "" {
		return item.MetadataGroupKey
	}
	return item.SourceGroupKey
}

func planMediaGroups(items []batchMediaItem) [][]batchMediaItem {
	return planMediaGroupsWithMetadata(items, false)
}

func (t *Telegram) planMediaGroups(items []batchMediaItem) [][]batchMediaItem {
	return planMediaGroupsWithMetadata(items, t.config.UseMetadataAlbum)
}

func planMediaGroupsWithMetadata(items []batchMediaItem, useMetadata bool) [][]batchMediaItem {
	groups := make([][]batchMediaItem, 0, len(items))
	for i := 0; i < len(items); {
		item := items[i]
		if item.useSingleSave || !item.albumEligible || batchGroupKey(item.item, useMetadata) == "" {
			groups = append(groups, items[i:i+1])
			i++
			continue
		}
		end := i + 1
		for end < len(items) && end-i < tglimit.MaxAlbumItems {
			next := items[end]
			if next.useSingleSave || !next.albumEligible || next.chatID != item.chatID || batchGroupKey(next.item, useMetadata) != batchGroupKey(item.item, useMetadata) {
				break
			}
			end++
		}
		groups = append(groups, items[i:end])
		i = end
	}
	return groups
}

func batchItemUploadProgress(
	mediaItem batchMediaItem,
	onProgress func(index int, uploaded, total int64),
) *uploadProgress {
	if onProgress == nil {
		return nil
	}
	return newUploadProgress(mediaItem.item.Size, func(uploaded, total int64) {
		onProgress(mediaItem.index, uploaded, total)
	})
}

// saveMediaGroup sends one planned group (a single oversized item, an album,
// or the album's per-item fallback) and returns the stored path of every
// item in group order; an item the backend skipped keeps an empty path.
func (t *Telegram) saveMediaGroup(
	ctx context.Context,
	tctx *ext.Context,
	group []batchMediaItem,
	onProgress func(index int, uploaded, total int64),
) ([]string, error) {
	overwrite := overwriteRequested(ctx)
	// Claim every destination before the first send: the ledger's unique index,
	// not a pre-flight check, decides which save owns a name, so two saves of
	// the same album can never land on the same ledger rows.
	resolved := make([]string, len(group))
	claimed := make([]bool, len(group))
	for i, mediaItem := range group {
		resolved[i] = path.Clean(mediaItem.item.StoragePath)
		if overwrite {
			continue
		}
		claimedPath, err := t.claimPath(ctx, mediaItem.item.StoragePath)
		if err != nil {
			t.releaseClaims(ctx, resolved[:i], claimed[:i])
			return nil, err
		}
		resolved[i] = claimedPath
		claimed[i] = true
	}
	// releaseUndelivered gives back the claims of items that were not sent, so a
	// retry can take the same names again.
	releaseUndelivered := func(delivered []string) {
		for i := range group {
			if i < len(delivered) && delivered[i] != "" {
				continue
			}
			t.releaseClaims(ctx, resolved[i:i+1], claimed[i:i+1])
		}
	}
	var (
		skipLargeErr error
		savedPaths   []string
	)
	err := retry.Retry(func() error {
		if len(group) == 1 && group[0].useSingleSave {
			mediaItem := group[0]
			item := mediaItem.item
			if _, err := item.Reader.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("failed to seek batch item: %w", err)
			}
			itemCtx := context.WithValue(ctx, ctxkey.ContentLength, item.Size)
			itemCtx = storagetypes.WithMessageMetadata(itemCtx, item.MetadataJSON)
			if item.PreserveCaption {
				itemCtx = storagetypes.WithSourceCaption(itemCtx, item.Caption)
			}
			serr := t.uploadReserved(itemCtx, item.Reader, resolved[0], batchItemUploadProgress(mediaItem, onProgress))
			if errors.Is(serr, storagetypes.ErrSkippedLarge) {
				// SkipLarge is a configured outcome, not a failure: stop the
				// retry loop (nil ends it) and surface the sentinel below so
				// the task layer marks the item skipped instead of failed.
				skipLargeErr = serr
				return nil
			}
			if serr == nil {
				savedPaths = []string{resolved[0]}
			}
			return serr
		}
		if err := t.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit failed: %w", err)
		}

		prepared := make([]preparedMedia, 0, len(group))
		emptyCaption := ""
		for index, mediaItem := range group {
			item := mediaItem.item
			if _, err := item.Reader.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("failed to seek batch item: %w", err)
			}
			captionOverride := &emptyCaption
			if index == 0 {
				captionOverride = t.albumCaption(item)
			}
			progress := batchItemUploadProgress(mediaItem, onProgress)
			media, err := t.prepareMedia(ctx, tctx, item.Reader, resolved[index], item.Size, captionOverride, progress)
			if err != nil {
				return err
			}
			prepared = append(prepared, *media)
		}

		builder := t.sendBuilder(tctx.Sender.WithUploader(prepared[0].uploader).To(prepared[0].peer))
		if len(prepared) == 1 {
			updates, err := builder.Media(ctx, prepared[0].media)
			if err != nil {
				return err
			}
			_, chatID := t.target(tctx, resolved[0])
			t.recordDelivered(ctx, tctx, chatID, resolved[:1], storagetypes.DeliveredMessageIDs(updates), group[0].item.Size)
			savedPaths = append([]string(nil), resolved...)
			return nil
		}
		media := make([]message.MultiMediaOption, len(prepared))
		for i := range prepared {
			media[i] = prepared[i].media
		}
		updates, err := builder.Album(ctx, media[0], media[1:]...)
		if err != nil {
			return fmt.Errorf("failed to send media album: %w", err)
		}
		_, chatID := t.target(tctx, resolved[0])
		t.recordDelivered(ctx, tctx, chatID, resolved, storagetypes.DeliveredMessageIDs(updates), 0)
		savedPaths = append([]string(nil), resolved...)
		return nil
	}, retry.Context(ctx), retry.RetryTimes(uint(config.C().Retry)))
	if skipLargeErr != nil {
		releaseUndelivered(nil)
		return nil, skipLargeErr
	}
	if err == nil {
		if overwrite {
			t.recordUnclaimedPaths(ctx, savedPaths)
		}
		return savedPaths, nil
	}
	if len(group) == 1 || !isMediaRejectedByTelegram(err) {
		releaseUndelivered(nil)
		return savedPaths, err
	}
	// Telegram rejected the album as a whole (MEDIA_*): the group send is
	// atomic, nothing was delivered, so the items can still be saved one by
	// one — one problematic file must not doom its whole group. Losing the
	// album grouping beats losing the files.
	log.FromContext(ctx).Warnf("Album send rejected by Telegram (%v), falling back to %d individual message(s)", err, len(group))
	// delivered is aligned with group: an item that ends up unsent keeps an
	// empty path so the caller can still map results by position.
	delivered := make([]string, len(group))
	var firstErr error
	for position, mediaItem := range group {
		item := mediaItem.item
		if _, serr := item.Reader.Seek(0, io.SeekStart); serr != nil {
			firstErr = fmt.Errorf("album send rejected (%v); seek %s for single send: %w", err, item.StoragePath, serr)
			break
		}
		itemCtx := context.WithValue(ctx, ctxkey.ContentLength, item.Size)
		itemCtx = storagetypes.WithMessageMetadata(itemCtx, item.MetadataJSON)
		if item.PreserveCaption {
			itemCtx = storagetypes.WithSourceCaption(itemCtx, item.Caption)
		}
		serr := t.uploadReserved(itemCtx, item.Reader, resolved[position], batchItemUploadProgress(mediaItem, onProgress))
		if serr != nil {
			if errors.Is(serr, storagetypes.ErrSkippedLarge) {
				// A configured skip is not a failure: leave the item out and
				// keep delivering the rest of the group.
				log.FromContext(ctx).Infof("Album fallback: skipping oversize file %s (SkipLarge)", item.StoragePath)
				continue
			}
			firstErr = fmt.Errorf("album send rejected (%v); single send of %s failed too: %w", err, item.StoragePath, serr)
			break
		}
		delivered[position] = resolved[position]
	}
	// Delivered items keep their claim as the ledger record; the rest go back.
	releaseUndelivered(delivered)
	if overwrite {
		sent := make([]string, 0, len(delivered))
		for _, storedPath := range delivered {
			if storedPath != "" {
				sent = append(sent, storedPath)
			}
		}
		t.recordUnclaimedPaths(ctx, sent)
	}
	return delivered, firstErr
}

// releaseClaims drops the claims of the group items that were actually made.
func (t *Telegram) releaseClaims(ctx context.Context, paths []string, claimed []bool) {
	for i, p := range paths {
		if i < len(claimed) && claimed[i] {
			t.releaseClaim(ctx, p)
		}
	}
}

// recordUnclaimedPaths indexes paths saved without a prior claim (overwrite
// saves). A ledger failure is logged: the file is already in the chat, so
// failing the task would only cause a duplicate on retry.
func (t *Telegram) recordUnclaimedPaths(ctx context.Context, paths []string) {
	if len(paths) == 0 {
		return
	}
	if err := t.recordSaved(ctx, paths...); err != nil {
		log.FromContext(ctx).Warnf("Failed to record saved paths: %v", err)
	}
}

// isMediaRejectedByTelegram reports whether err is Telegram refusing the
// media itself (not a transport/peer problem) — the cases where the album
// request was rejected atomically and per-item sends are still worth trying.
func isMediaRejectedByTelegram(err error) bool {
	return tgerr.Is(err, "MEDIA_INVALID") ||
		tgerr.Is(err, "MEDIA_EMPTY") ||
		tgerr.Is(err, "MEDIA_FILE_INVALID")
}

// SkipLargeLimit reports the size above which this storage drops uploads
// when SkipLarge is enabled, so callers can skip before downloading.
func (t *Telegram) SkipLargeLimit(ctx context.Context) (int64, bool) {
	if !t.config.SkipLarge {
		return 0, false
	}
	return maxUploadFileSize(tgutil.ExtFromContext(ctx)), true
}

// SendExistingMedia re-sends media that already lives on Telegram into this
// storage's configured chat — no download, no re-upload. The destination is
// pinned to the configured chat id: the storage path is bookkeeping only and
// must never steer the message into an attacker-chosen chat. The send rides
// sendCtx, the account that fetched the source media, because access hashes
// and file references are account-scoped.
//
// The media/request structures carry access hashes and file references and
// must never be logged — only scalar fields of the outcome may be.
func (t *Telegram) SendExistingMedia(ctx context.Context, sendCtx *ext.Context, media tg.InputMediaClass, storagePath, caption string) error {
	storagePath = path.Clean(storagePath)
	if sendCtx == nil {
		return fmt.Errorf("%w: no client context to send from", storagetypes.ErrResendPreflight)
	}
	// The destination is pinned to the configured chat; a storage path that
	// redirects to another chat cannot be represented by a resend, so fall
	// back to the upload path, which honors the redirect.
	if _, chatID := t.target(sendCtx, storagePath); chatID != t.config.ChatID {
		return fmt.Errorf("%w: storage path targets chat %d, resend only supports the configured chat %d", storagetypes.ErrResendPreflight, chatID, t.config.ChatID)
	}
	peer := tryGetInputPeer(sendCtx, t.config.ChatID)
	if peer == nil || peer.Zero() {
		return fmt.Errorf("%w: no input peer for chat %d on the sending account", storagetypes.ErrResendPreflight, t.config.ChatID)
	}
	if err := t.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("rate limit failed: %w", err)
	}
	var captionOpts []message.StyledTextOption
	if caption != "" {
		captionOpts = append(captionOpts, styling.Plain(caption))
	}
	updates, err := t.sendBuilder(sendCtx.Sender.To(peer)).Media(ctx, message.Media(media, captionOpts...))
	if err != nil {
		return err
	}
	// The message is already in the chat, so a ledger failure is logged: the
	// file exists either way, and failing the task would only re-send it.
	if err := t.recordSaved(ctx, storagePath); err != nil {
		log.FromContext(ctx).Warnf("Failed to record resent path %s: %v", storagePath, err)
	}
	t.recordDelivered(ctx, sendCtx, t.config.ChatID, []string{storagePath}, storagetypes.DeliveredMessageIDs(updates), 0)
	return nil
}

func (t *Telegram) CannotStream() string {
	return "Telegram storage must use a ReaderSeeker"
}

func (t *Telegram) splitUpload(
	ctx context.Context,
	tctx *ext.Context,
	r io.Reader,
	filename string,
	upler *uploader.Uploader,
	peer tg.InputPeerClass,
	fileSize, splitSize int64,
	progress *uploadProgress,
) error {
	tempId := xid.New().String()
	// Keep a readable part name, but strip glob metacharacters: the base is
	// reused as a filepath.Glob pattern below.
	stem, _, _ := strings.Cut(filename, ".")
	stem = fsutil.SafeBaseName(stem)
	stem = strings.NewReplacer("*", "_", "?", "_", "[", "_", "]", "_", "\\", "_").Replace(stem)
	if stem == "" || stem == "." || stem == ".." {
		stem = tempId
	}
	outputBase := filepath.Join(config.C().Temp.BasePath, tempId, stem)
	defer func() {
		if err := os.RemoveAll(filepath.Join(config.C().Temp.BasePath, tempId)); err != nil {
			log.FromContext(ctx).Warnf("Failed to cleanup temp split files: %s", err)
		}
	}()
	if err := CreateSplitZip(ctx, r, fileSize, fsutil.SafeBaseName(filename), outputBase, splitSize); err != nil {
		return fmt.Errorf("failed to create split zip: %w", err)
	}
	matched, err := filepath.Glob(outputBase + ".z*")
	if err != nil {
		return fmt.Errorf("failed to glob split files: %w", err)
	}
	if len(matched) == 0 {
		return fmt.Errorf("split upload produced no parts")
	}
	inputFiles := make([]tg.InputFileClass, 0, len(matched))
	if progress != nil {
		var uploadSize int64
		for _, partPath := range matched {
			partInfo, err := os.Stat(partPath)
			if err != nil {
				return fmt.Errorf("failed to stat split part %s: %w", partPath, err)
			}
			uploadSize += partInfo.Size()
		}
		progress.reset(uploadSize)
	}
	for _, partPath := range matched {
		// 串行上传, 不然容易被tg风控
		err = func() error {
			partFile, err := os.Open(partPath)
			if err != nil {
				return fmt.Errorf("failed to open split part %s: %w", partPath, err)
			}
			defer partFile.Close()
			partInfo, err := partFile.Stat()
			if err != nil {
				return fmt.Errorf("failed to stat split part %s: %w", partPath, err)
			}
			partFileSize := partInfo.Size()
			partName := filepath.Base(partPath)
			if err := ctx.Err(); err != nil {
				return err
			}
			partInputFile, err := upler.Upload(ctx, uploader.NewUpload(partName, partFile, partFileSize))
			if err != nil {
				return fmt.Errorf("failed to upload split part %s: %w", partPath, err)
			}
			inputFiles = append(inputFiles, partInputFile)
			return nil
		}()
		if err != nil {
			return fmt.Errorf("failed to upload split part %s: %w", partPath, err)
		}
	}
	if len(inputFiles) == 1 {
		// shoud not happen as we already check fileSize > splitSize
		doc := message.UploadedDocument(inputFiles[0]).
			Filename(filepath.Base(matched[0])).
			ForceFile(true).
			MIME("application/zip")
		_, err = t.sendBuilder(tctx.Sender.
			WithUploader(upler).
			To(peer)).
			Media(ctx, doc)
		return err
	}

	if len(inputFiles) == 0 {
		return fmt.Errorf("split upload produced no parts")
	}

	multiMedia := make([]message.MultiMediaOption, 0, len(inputFiles))
	for i, inputFile := range inputFiles {
		doc := message.UploadedDocument(inputFile).
			Filename(filepath.Base(matched[i])).
			MIME("application/zip")
		multiMedia = append(multiMedia, doc)
	}

	sender := tctx.Sender

	if len(multiMedia) <= tglimit.MaxAlbumItems {
		_, err = t.sendBuilder(sender.WithUploader(upler).
			To(peer)).
			Album(ctx, multiMedia[0], multiMedia[1:]...)
		return err
	}

	for i := 0; i < len(multiMedia); i += tglimit.MaxAlbumItems {
		end := min(i+tglimit.MaxAlbumItems, len(multiMedia))
		batch := multiMedia[i:end]
		_, err = t.sendBuilder(sender.WithUploader(upler).
			To(peer)).
			Album(ctx, batch[0], batch[1:]...)
		if err != nil {
			return fmt.Errorf("failed to send album batch: %w", err)
		}
	}
	return nil

}

// Close releases nothing: this backend keeps no connections or goroutines of
// its own, it only borrows the client contexts handed to each call. It exists
// so every storage satisfies StorageCloser and a reload can retire a
// generation uniformly.
func (t *Telegram) Close() {}
