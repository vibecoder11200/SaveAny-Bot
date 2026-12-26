package tdler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/krau/SaveAny-Bot/common/utils/dlutil"
	"golang.org/x/sync/errgroup"

	"github.com/krau/SaveAny-Bot/common/utils/rpclimit"
	"github.com/krau/SaveAny-Bot/config"
	"github.com/krau/SaveAny-Bot/pkg/consts/tglimit"
	"github.com/krau/SaveAny-Bot/pkg/tfile"
)

const maxChunkRetries = 20

// chunkRetryLimit returns the configured timeout retry limit for one chunk.
func chunkRetryLimit() int {
	limit := config.C().ChunkRetries
	if limit < 1 {
		return maxChunkRetries
	}
	return limit
}

// errCDNRedirect reports a chunk served from a CDN. Raw upload.getFile
// requests cannot follow CDN redirects (they need gotd's re-hash dance), so
// the download falls back to the plain downloader, which handles them.
var errCDNRedirect = errors.New("CDN redirect")

func partPathOf(bitmapPath string) string {
	return strings.TrimSuffix(bitmapPath, ".bitmap")
}

// resumeBitmap records which partSize-aligned blocks of a download have been
// durably written, so an interrupted download can continue after a restart.
// The bitmap file is rewritten atomically after every completed block.
type resumeBitmap struct {
	PartSize         int      `json:"part_size"`
	Size             int64    `json:"size"`
	Blocks           []uint64 `json:"blocks"`
	SourceKind       string   `json:"source_kind,omitempty"`
	SourceID         int64    `json:"source_id,omitempty"`
	SourceAccessHash int64    `json:"source_access_hash,omitempty"`

	mu       sync.Mutex
	dirty    int
	lastSave time.Time
}

func newResumeBitmap(size int64, identity tfile.FileIdentity) *resumeBitmap {
	b := &resumeBitmap{
		PartSize:         tglimit.MaxPartSize,
		Size:             size,
		SourceKind:       identity.Kind,
		SourceID:         identity.ID,
		SourceAccessHash: identity.AccessHash,
	}
	b.ensureBlocks()
	return b
}

func (b *resumeBitmap) matches(identity tfile.FileIdentity) bool {
	if b.SourceKind == "" && b.SourceID == 0 && b.SourceAccessHash == 0 {
		// State written by an earlier version without identity metadata.
		return true
	}
	return b.SourceKind == identity.Kind && b.SourceID == identity.ID && b.SourceAccessHash == identity.AccessHash
}

func (b *resumeBitmap) ensureBlocks() {
	if need := (b.blockCount() + 63) / 64; len(b.Blocks) < need {
		b.Blocks = make([]uint64, need)
	}
}

func (b *resumeBitmap) blockCount() int {
	return int((b.Size + int64(b.PartSize) - 1) / int64(b.PartSize))
}

func (b *resumeBitmap) isDone(block int) bool {
	return b.Blocks[block/64]&(1<<uint(block%64)) != 0
}

func (b *resumeBitmap) markDone(block int) {
	b.Blocks[block/64] |= 1 << uint(block%64)
}

func (b *resumeBitmap) complete() bool {
	for block := 0; block < b.blockCount(); block++ {
		if !b.isDone(block) {
			return false
		}
	}
	return true
}

func (b *resumeBitmap) missingBlocks() []int {
	missing := make([]int, 0, b.blockCount())
	for block := 0; block < b.blockCount(); block++ {
		if !b.isDone(block) {
			missing = append(missing, block)
		}
	}
	return missing
}

// coveredBytes returns the byte range the bitmap claims is durably written:
// through the highest completed block, capped at the expected size.
func (b *resumeBitmap) coveredBytes() int64 {
	highest := -1
	for word := range b.Blocks {
		if b.Blocks[word] == 0 {
			continue
		}
		bit := 63 - bits.LeadingZeros64(b.Blocks[word])
		if block := word*64 + bit; block > highest {
			highest = block
		}
	}
	if highest < 0 {
		return 0
	}
	covered := int64(highest+1) * int64(b.PartSize)
	return min(covered, b.Size)
}

// maxResumableSize bounds the bitmap allocation derived from a (possibly
// corrupt) size field: 1 TiB needs ~16 KiB of bitmap words, far above any
// real Telegram file.
const maxResumableSize int64 = 1 << 40

func loadResumeBitmap(path string) (*resumeBitmap, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read resume bitmap: %w", err)
	}
	var b resumeBitmap
	if err := json.Unmarshal(data, &b); err != nil {
		// 无法解析的位图 (外部损坏): 删除并视为不存在, 全量重下自愈。
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return nil, fmt.Errorf("remove invalid resume bitmap: %w", removeErr)
		}
		return nil, nil
	}
	// 位图只写 PartSize=MaxPartSize; 其他值或超大 size 都是损坏数据,
	// 在按 size 分配内存前拒绝, 防止构造的位图触发巨量分配。
	if b.PartSize != tglimit.MaxPartSize || b.Size > maxResumableSize {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return nil, fmt.Errorf("remove incompatible resume bitmap: %w", removeErr)
		}
		return nil, nil
	}
	b.ensureBlocks()
	return &b, nil
}

func (b *resumeBitmap) save(path string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.saveLocked(path)
}

func (b *resumeBitmap) saveLocked(path string) error {
	data, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("marshal resume bitmap: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write resume bitmap: %w", err)
	}
	return os.Rename(tmp, path)
}

// markAndSave records a completed block and persists the bitmap at most once
// per second or every 16 blocks. syncData must make the block's bytes durable
// BEFORE the marker is written: otherwise a power loss can leave the bitmap
// claiming blocks whose data pages were never flushed, and resume would skip
// them as complete (a silent zero-hole). A crash between the write and the
// synced save only re-downloads those blocks.
func (b *resumeBitmap) markAndSave(block int, path string, syncData func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.markDone(block)
	b.dirty++
	if b.dirty < 16 && !b.lastSave.IsZero() && time.Since(b.lastSave) < time.Second {
		return nil
	}
	if syncData != nil {
		if err := syncData(); err != nil {
			return fmt.Errorf("sync data before resume bitmap: %w", err)
		}
	}
	if err := b.saveLocked(path); err != nil {
		return err
	}
	b.dirty = 0
	b.lastSave = time.Now()
	return nil
}

func (b *resumeBitmap) flush(path string, syncData func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dirty == 0 {
		return nil
	}
	if syncData != nil {
		if err := syncData(); err != nil {
			return fmt.Errorf("sync data before resume bitmap: %w", err)
		}
	}
	if err := b.saveLocked(path); err != nil {
		return err
	}
	b.dirty = 0
	b.lastSave = time.Now()
	return nil
}

func isRetryableChunkError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if tgerr.Is(err, tg.ErrTimeout) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	// gotd's RPC engine closes in-flight requests when it reconnects. The
	// wrapped engine error has no exported type, so match its stable text.
	message := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"engine forcibly closed",
		"connection reset by peer",
		"connection closed",
		"broken pipe",
		"retryuntilack",
		"retry limit reached",
		"use of closed network connection",
	} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}

func waitChunkRetry(ctx context.Context, attempt int) error {
	delay := 100 * time.Millisecond
	if attempt > 1 {
		delay = min(100*time.Millisecond<<min(attempt-1, 5), 5*time.Second)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// fetchChunk downloads one partSize-aligned chunk, retrying flood waits and
// transient transport errors like gotd's downloader does.
// maxResumeRefreshes bounds how many times one download may refresh its
// file reference: a long batch can outlive several reference lifetimes
// (~2 hours each), but an endless refresh loop means the file will simply
// never download.
const maxResumeRefreshes = 2

// chunkRefresher serializes FILE_REFERENCE_EXPIRED recovery across the
// parallel chunk goroutines of one resumable download: exactly one refresh
// happens at a time, and goroutines that raced a sibling's refresh reuse the
// fresh location without spending extra budget.
type chunkRefresher struct {
	mu     sync.Mutex
	file   tfile.TGFile
	budget int
}

func newChunkRefresher(file tfile.TGFile) *chunkRefresher {
	return &chunkRefresher{file: file, budget: maxResumeRefreshes}
}

// refresh handles FILE_REFERENCE_EXPIRED reported for stale: the first
// goroutine to hit it refreshes the reference in place; a goroutine whose
// request raced an already-applied refresh reuses the fresh location without
// spending budget. ok is false when the download must fail (no source
// message, refresh error, budget exhausted).
func (r *chunkRefresher) refresh(ctx context.Context, stale tg.InputFileLocationClass) (tg.InputFileLocationClass, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file.Location() != stale {
		// A sibling goroutine refreshed while this request was in flight;
		// reuse its result without spending budget.
		return r.file.Location(), true, nil
	}
	if r.budget <= 0 {
		return nil, false, fmt.Errorf("file reference refresh budget exhausted")
	}
	msgFile, ok := r.file.(tfile.TGFileMessage)
	if !ok || msgFile.Message() == nil {
		return nil, false, fmt.Errorf("file carries no source message to refresh")
	}
	r.budget--
	log.FromContext(ctx).Warnf("File reference expired mid-resume, refreshing (attempt %d/%d)", maxResumeRefreshes-r.budget, maxResumeRefreshes)
	if err := RefreshFileLocation(ctx, msgFile); err != nil {
		return nil, false, err
	}
	return r.file.Location(), true, nil
}

func fetchChunk(
	ctx context.Context,
	client downloader.Client,
	refresher *chunkRefresher,
	offset int64,
	limit int,
) ([]byte, error) {
	req := &tg.UploadGetFileRequest{
		Location: nil, // set per attempt from the (refreshable) file location
		Offset:   offset,
		Limit:    limit,
	}
	retries := 0
	retryLimit := chunkRetryLimit()
	for {
		req.Location = refresher.file.Location()
		res, err := client.UploadGetFile(ctx, req)
		if err == nil {
			switch r := res.(type) {
			case *tg.UploadFile:
				if len(r.Bytes) > limit {
					return nil, fmt.Errorf("get chunk at %d: server returned %d bytes, limit %d", offset, len(r.Bytes), limit)
				}
				return r.Bytes, nil
			case *tg.UploadFileCDNRedirect:
				return nil, fmt.Errorf("%w (dc %d)", errCDNRedirect, r.DCID)
			default:
				return nil, fmt.Errorf("unexpected upload.getFile response %T", res)
			}
		}
		if IsFileReferenceExpired(err) {
			// Telegram rejects the whole upload.getFile when the embedded
			// reference went stale: refresh once and let every sibling
			// goroutine pick up the new location.
			newLoc, ok, rerr := refresher.refresh(ctx, req.Location)
			if rerr != nil || !ok {
				rerr = errors.Join(err, rerr)
				return nil, fmt.Errorf("get chunk at %d: %w", offset, rerr)
			}
			req.Location = newLoc
			continue
		}
		if d, ok := tgerr.AsFloodWait(err); ok && d > dlutil.MaxAutoFloodWait {
			// The floodwait middleware refused to sleep a wait this long
			// (it would outlast the stall watchdog and the task would die
			// mislabeled as stalled); sleeping it here would recreate
			// that. Fail fast with the honest cause instead — the
			// task-level retry decides what happens next.
			return nil, fmt.Errorf("get chunk at %d: flood wait %s exceeds the auto-wait cap %s: %w",
				offset, d, dlutil.MaxAutoFloodWait, err)
		}
		if flood, ferr := tgerr.FloodWait(ctx, err); ferr != nil {
			if flood {
				// FloodWait already slept; retry.
				continue
			}
			if isRetryableChunkError(ctx, ferr) {
				retries++
				if retries >= retryLimit {
					return nil, fmt.Errorf("get chunk at %d: retry limit reached: %w", offset, ferr)
				}
				log.FromContext(ctx).Debugf(
					"Retrying chunk at %d after transient error (%d/%d): %v",
					offset, retries, retryLimit, ferr,
				)
				if werr := waitChunkRetry(ctx, retries); werr != nil {
					return nil, fmt.Errorf("get chunk at %d: %w", offset, werr)
				}
				continue
			}
			return nil, fmt.Errorf("get chunk at %d: %w", offset, ferr)
		}
	}
}

// DownloadResumable downloads file to w in partSize chunks, skipping blocks
// already recorded as complete in bitmapPath and persisting every completed
// block so an interrupted download can resume. A missing or incompatible
// bitmap starts a full download. Requires a known, non-zero file size.
func DownloadResumable(
	ctx context.Context,
	file tfile.TGFile,
	w io.WriterAt,
	threads int,
	bitmapPath string,
	meter *dlutil.FloodWaitMeter,
	syncData func() error,
) error {
	if file.Size() <= 0 {
		return fmt.Errorf("resumable download requires a known size")
	}
	if threads < 1 {
		threads = 1
	}
	bm, err := loadResumeBitmap(bitmapPath)
	if err != nil {
		return err
	}
	if bm != nil && !bm.matches(tfile.Identity(file.Location())) {
		if err := os.Remove(bitmapPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale resume bitmap: %w", err)
		}
		bm = nil
	}
	// 位图描述的数据文件 (bitmapPath 去掉 .bitmap 后缀) 必须存在且非空,
	// 且至少覆盖位图标记为完成的最大块范围: 若缺失、为空或更短,
	// 已标记完成的块字节已丢失, 必须重置位图全量重下 (否则 WriteAt 会
	// 在文件中留下零字节洞, 而最终尺寸校验恰好通过, 造成静默损坏)。
	if bm != nil {
		if stat, err := os.Stat(partPathOf(bitmapPath)); err != nil || stat.Size() < bm.coveredBytes() {
			if err := os.Remove(bitmapPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("reset stale resume bitmap: %w", err)
			}
			bm = nil
		}
	}
	if bm == nil || bm.PartSize != tglimit.MaxPartSize || bm.Size != file.Size() {
		// 位图缺失或不兼容: 截断旧的部分文件, 避免残留尾部字节导致最终大小校验失败。
		if err := os.Truncate(partPathOf(bitmapPath), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("truncate stale part file: %w", err)
		}
		bm = newResumeBitmap(file.Size(), tfile.Identity(file.Location()))
		if err := bm.save(bitmapPath); err != nil {
			return err
		}
	}
	missing := bm.missingBlocks()
	if len(missing) == 0 {
		return nil
	}

	client := meteringClient(rpclimit.WrapDownloader(file.Dler()), meter)
	refresher := newChunkRefresher(file)
	var writeMu sync.Mutex
	eg, gctx := errgroup.WithContext(ctx)
	eg.SetLimit(threads)
	for _, block := range missing {
		if err := gctx.Err(); err != nil {
			break
		}
		eg.Go(func() error {
			offset := int64(block) * int64(bm.PartSize)
			data, err := fetchChunk(gctx, client, refresher, offset, bm.PartSize)
			if err != nil {
				return err
			}
			want := int64(bm.PartSize)
			if offset+want > bm.Size {
				want = bm.Size - offset
			}
			if int64(len(data)) != want {
				return fmt.Errorf("chunk at offset %d has size %d, want %d", offset, len(data), want)
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			n, err := w.WriteAt(data, offset)
			if err != nil {
				return fmt.Errorf("write chunk at offset %d: %w", offset, err)
			}
			if n != len(data) {
				return fmt.Errorf("write chunk at offset %d: short write %d/%d", offset, n, len(data))
			}
			return bm.markAndSave(block, bitmapPath, syncData)
		})
	}
	err = eg.Wait()
	if flushErr := bm.flush(bitmapPath, syncData); flushErr != nil {
		return flushErr
	}
	if err != nil {
		if errors.Is(err, errCDNRedirect) {
			// CDN 托管的文件无法用裸 upload.getFile 续传, 回退到 gotd 下载器
			// (它内部处理 CDN 重定向), 全量重下本文件。
			log.FromContext(ctx).Warn("File served from CDN, falling back to plain downloader")
			if _, err := newDownloader(file, meter).Parallel(ctx, w); err != nil {
				return fmt.Errorf("plain download after CDN redirect: %w", err)
			}
			return nil
		}
		return err
	}
	if !bm.complete() {
		return fmt.Errorf("download finished with missing blocks")
	}
	return nil
}

// RemoveResumeState deletes the bitmap file of a completed download.
func RemoveResumeState(bitmapPath string) error {
	if err := os.Remove(bitmapPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove resume bitmap: %w", err)
	}
	if err := os.Remove(bitmapPath + ".tmp"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove resume bitmap temp: %w", err)
	}
	return nil
}

// ResumeStatePath returns the bitmap path for a download cache file.
func ResumeStatePath(cachePath string) string {
	return cachePath + ".bitmap"
}
