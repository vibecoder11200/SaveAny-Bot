# Upstream drift recon — SaveAny-Bot `v1.0.0-beta.9` → `v1.1.0`

- **Timestamp:** 2026-12-26 (research run)
- **Fork HEAD:** `67bec85` — Merge upstream/main (v1.0.0-beta.7..beta.9), 2026-11-19
- **Last-merged upstream commit:** `9ecb6ca` — `v1.0.0-beta.9`, 2026-11-17
- **Upstream tip at research time:** `e9d5a93` — `v1.1.0`, 2026-12-21
- **Drift:** 27 upstream commits, 147 files, +6,200/−1,192 lines
- **Fork delta since the last merge:** 145 code/docs files (excluding `plans/`), +10,247/−479 lines

## TL;DR

The fork is **four upstream releases behind** (`beta.10`, `beta.11`, `beta.12`, `beta.13`, `v1.0.0`, `v1.1.0`).
The merge is mechanically tractable — **11 conflicted files**, of which only **4 carry real semantic risk**:

1. **Schema-version collision:** upstream now claims DB schema `2` for `users.merge_forward`; the fork already uses `2` for its dedup/watch tables. Upstream's step must become `3`, never silently marked applied.
2. **Core lifecycle rewrite:** upstream replaced the worker's inline record handling with `core/lifecycle.go` (`TransitionTaskRecord`, `FinishTaskRecord`, `RunExclusive` publish guard, artifact cleaners). The fork must adopt it and re-apply only its two divergences (task-record persistence on enqueue failure, `core.StartTime`).
3. **Two skip sentinels:** upstream added `storagetypes.ErrUploadSkipped` + `WithRequiredUpload` (web upload must fail on SkipLarge); the fork already has `ErrSkippedLarge` (task layers mark skipped). They must compose, not replace each other.
4. **Merge-forward × fork batch path:** upstream's per-user merge-forward feature rewrote `CreateAndAddBatchTGFileTaskWithEdit` into `...WithOptions`; the fork's dedup pre-check, SkipLarge, album captions and conflict strategy must be re-threaded through the new function.

A **trial merge** was executed in a scratch worktree (`D:/tmp/sab-merge-test`, detached HEAD, not committed). After resolving the 11 conflicts and two upstream-test mismatches, the tree is green on Windows:

```
go build ./...                                  OK
go build -tags=no_jsparser,no_playwright ./...  OK
go build -tags=sqlite_glebarez ./...            OK
go vet ./...                                    OK
go test ./...                                   OK
go test -tags=sqlite_glebarez ./...             OK
go test -tags=e2e ./e2e/...                     OK
```

Two upstream tests needed fork-aware fixes: constructor arity in `app/cleanup_test.go` (fork added `userID` params) and a hardcoded `/` path assertion in `e2e/task_test.go` (local storage returns OS paths on Windows).

## 1. Upstream releases since the last merge

| Tag | Commit | Date | Headline |
|---|---|---|---|
| `v1.0.0-beta.10` | `9792d4c` | 2026-11-21 | callback error alerts; recovery stops retrying encoding errors; empty dir menus; sidecar length; WebDAV escaping |
| `v1.0.0-beta.11` | `746ed88` | 2026-11-25 | yt-dlp executable + cookies; parser fallback; plugin JSON POST; local hardlink fallback; moejs 0.1.1 |
| `v1.0.0-beta.12` | `1474557` | 2026-11-26 | **web local upload (#268)**, staged uploads, upload task type, WebDAV/AList upload timeouts, core lifecycle split |
| `v1.0.0-beta.13` | `902c20e` | 2026-12-01 | generic artifact cleaners; relay message + download cache cleanup on cancel |
| `v1.0.0` | `2f05f61` | 2026-12-20 | docs refresh, release workflow serialization, Docker defaults to stable, log level `info`, API auth hardening, dep bumps |
| `v1.1.0` | `e9d5a93` | 2026-12-21 | **per-user merge-forward mode** (timed media batching), schema v2, web toggle, album/rule path fixes |

## 2. What upstream added

### 2.1 Features

- **Web local upload** (`POST /api/v1/uploads`): raw-body staging under `Temp.BasePath/web-upload/<taskID>/payload`, new `upload` task type, `core/tasks/localupload`, `common/upload/staging.go`, `web.max_upload_size_mb` (default 4096), upload progress/path reporting, task cleanup of staging on terminal status, web UI upload dialog.
- **Merge-forward mode** (per user, `/config` + web Users page + API): all media sent/forwarded inside `media_group_timeout` become one batch, even across different `GroupedID`s; saved into one new subdirectory named after the first file unless a rule supplies a concrete directory; `IS-ALBUM` rules match merged batches; single-item windows save normally; off by default. Schema v2 adds `users.merge_forward`.
- **Parser fallback**: `parsers.ParseWithContext` tries every matching parser in registration order and returns the first success; errors are joined only if all fail. `NamedParser` interface added for error labels.
- **Plugin JSON POST**: JS plugins get `postJSON(url, body)`; Danbooru example unwraps `getJSON`.
- **yt-dlp**: configurable executable path and Netscape cookies file, applied to both downloads and metadata lookups (`NewCommand`).
- **Storage**: configurable upload response-header timeouts for WebDAV/AList (separate upload client); consistent WebDAV path escaping; local filesystem publish fallback to rename when hard links are unsupported (FUSE/rclone); sidecar uploads set `ctxkey.ContentLength`; Telegram split/album sends use the request context (cancellation) instead of the ext context.

### 2.2 Fixes / refactors

- **Task lifecycle** (`core/lifecycle.go`): status transitions are conditional (`queued→running`, `running→terminal`), item rows + metadata commit atomically with the outcome, cancellation serialized with publication via `RunExclusive`/`WithPublishGuard`, upload staging cleaned on terminal/cancel, generic `ArtifactCleaner` registry, Tgfiles relay-message + cache cleanup on cancellation (not only uploads), `ErrTaskNotActive` for API cancel conflicts.
- **Relay/cache**: `tdler.CachePath`, `tdler.CleanupCache`, `relay.CleanupResumeStateAny`, cancellation checks before relay forward.
- **API**: token-login rate limit (same limiter as password login), logout cookie `Secure` matches config, Docker builds report the latest release instead of "not updatable", `responseWriter.Unwrap` for `http.ResponseController`, upload endpoint.
- **Bot**: callback errors now alert the user (`BotMsgCommonErrorActionFailed`).
- **Rules/albums**: `MatchedDirPath.Resolve(fallback)` avoids the literal `NEW-FOR-ALBUM` directory; non-album files no longer dropped; silent media groups and batch saves keep the default directory.
- **Recovery middleware**: no retries for local `encode payload`/`encode inner message` failures.
- **Deps**: gotd/td `0.163.0→0.180.0`, go-ytdlp `1.3.5→1.6.1`, moejs `0.1.0→0.1.1`, go-github `v30→v90`, ghselfupdate `1.0.1→1.0.2`, golang.org/x/* bumps, ncruces `0.35.3→0.39.0` (WASM v6), plus Dependabot-driven web UI updates.
- **Docker/release**: `docker-compose` image defaults to `stable`; release jobs serialized; `.dockerignore` added; default log level `info`; v1.0.0 docs rewrite (installation, migration, storages, parsers, API).

### 2.3 Docs

Upstream docs (`docs/content/{en,zh}`) now document web upload, merge-forward, yt-dlp path/cookies, storage upload timeouts, schema version 2, and v1.0.0 migration. OG/social metadata added.

## 3. Textual conflicts (trial merge)

| # | File | Nature | Resolution used in trial |
|---|---|---|---|
| 1 | `api/types.go` | both add user fields | keep `media_filter` + `merge_forward`; patches merge |
| 2 | `api/users.go` | response + patch handlers | keep both, validate `media_filter`, set `merge_forward` |
| 3 | `client/bot/handlers/utils/shortcut/tftask.go` | fork dedup/album branch vs upstream merge-forward (`WithOptions`, `Resolve`, `TreatAsAlbum`) | dedup pre-check first, then upstream `useMergedDir`/`useAlbumDir` branch |
| 4 | `client/bot/handlers/watch.go` | fork replaced the media-event loop with a shared intake | keep fork intake |
| 5 | `common/tdler/download_cache.go` | import-only | keep `dlutil` + upstream `fsutil`/`config` |
| 6 | `core/core.go` | fork enqueue-error handling vs upstream lifecycle extraction | **adopt upstream core.go/lifecycle.go**, re-apply fork `StartTime` + `ErrQueueClosed` record retention |
| 7 | `core/resume/resume.go` | both add task cases/fields | fork `UserID` on transfer + upstream `upload` rebuild case |
| 8 | `database/migration.go` | both claim schema 2 | fork keeps 2; upstream step renumbered to 3; `CurrentSchemaVersion=3` |
| 9 | `go.mod` / `go.sum` | dependency bump vs fork tool directive | upstream deps + `tool github.com/abice/go-enum`, `go mod tidy` |
| 10 | `storage/telegram/telegram.go` | 4 hunks: SkipLarge sentinel; `Media/Album(ctx)` vs `sendBuilder(tctx,…)` | combine: `skipsByPolicy` + `UploadRequired→ErrUploadSkipped` + `ErrSkippedLarge`; keep `sendBuilder` but pass `ctx` |

## 4. Semantic landmines (no conflict markers)

- **Schema apply order.** Production fork DBs are at version `2` (fork tables). Upstream's `2` (`merge_forward`) would be considered applied and never run. Renumber to `3` before any production deploy. Fresh DBs: `1` baseline → `2` fork tables → `3` upstream user column.
- **Upstream `runTask` assumes the record starts `queued`.** Fork-created records already do; verify retry/resume paths and the fork's `AddTaskWithSource` record retention on `ErrQueueClosed` survive.
- **Two skip sentinels.** `ErrSkippedLarge` is a configured outcome consumed by `tfile`/`batchtfile` (marks items skipped). `ErrUploadSkipped` is a hard error for required uploads. `common/upload.Save` currently retries `ErrSkippedLarge` because it only special-cases `ErrUploadSkipped`; unify there.
- **Cancellation semantics.** Upstream's `CancelTask` no longer runs the cancel hook for a task cancelled before it starts; it cleans artifacts instead. Accept upstream behavior or re-add the hook deliberately.
- **`ctx` vs `tctx` in Telegram sends.** Keeping the fork's `sendBuilder` wrapper is required for forum topics; upstream's switch to `ctx` is required for cancellation. Both compose.
- **Upstream tests assume upstream constructors.** `app/cleanup_test.go` calls `NewTGFileTask`/`NewBatchTGFileTask` without the fork's `userID` argument; pass `0`.
- **Upstream e2e assumes `/`.** `TestUploadTask` hardcodes `e2e-upload/uploaded_1.txt`; local storage returns `\` on Windows. Normalize with `filepath.ToSlash` in the test (do not change API path semantics).
- **`go generate` is not byte-idempotent.** The Go-installed `go-enum` writes a different header (`Version: v0.9.1`, `Built By: go install`) than the committed goreleaser output. Revert generated files; do not gate CI on `go generate`.
- **UI `dist` is untracked.** The main `Dockerfile` builds `web/ui` with pnpm; local/release builds need that stage to ship the new upload/merge-forward UI. Micro/pico intentionally ship no UI.
- **Schema is exposed via API.** `/api/v1/meta` returns `database.CurrentSchemaVersion`; with the fork it becomes `3`, so upstream docs that say `2` are wrong for the fork.

## 5. Trial-merge verification

Scratch worktree `D:/tmp/sab-merge-test` (detached at `67bec85`, merge of `upstream/main`, uncommitted):

| Check | Result |
|---|---|
| Conflicts | 11 files, resolved as §3 |
| `go build ./...` | pass |
| `go build -tags=no_jsparser,no_playwright ./...` | pass |
| `go build -tags=sqlite_glebarez ./...` | pass |
| `go vet ./...` | pass (after `app/cleanup_test.go` arity fixes) |
| `go test ./...` | pass (ncruces) |
| `go test -tags=sqlite_glebarez ./...` | pass |
| `go test -tags=e2e ./e2e/...` | pass (after Windows path normalization) |
| `go test -tags=e2e ./e2e/telegram/...` | pass |

Not yet exercised in the trial: production-DB upgrade from schema 2→3, web UI build (`pnpm`), Docker image builds, real Telegram/relay behavior, and a production-data dry run.

## 6. Fork features to preserve

From the fork's delta and `docs/fork/*`:

- 3-layer dedup + `/history` + `/purge` (per-user/storage, fail-open, API dedup off).
- Watch extensions: `storage:/dir:/msgre:/mediatype:`, catch-up cursors, album buffering, layered media filter, partial unique index.
- Ops: `/status`, `/id`, queue positions, owner persistence.
- Download guards: stall watchdog, flood-wait meter, progress-edit backoff.
- SkipLarge as a reported item state; forum-topic routing; Telegram saved-path ledger; resend by file id.
- v0→v1 importer (`--fork-db`), Windows SQLite DSN handling, pico/micro images.
- Task record as a persistence boundary (`ErrQueueClosed` keeps the row).

The trial merge preserves all of these; only the four semantic items in the TL;DR need a deliberate decision.

## 7. Options

| Approach | Assumption it depends on | Fails first when | Cost |
|---|---|---|---|
| **A. Merge upstream into a fork branch** (trial-proven) | Fork feature deltas stay small enough to re-thread | Upstream rewrites a file the fork owns heavily (as with `core/core.go`) | 11 conflicts + 2 test fixes; already measured |
| **B. Rebase fork commits onto `v1.1.0`** | Fork features are cleanly separable commits | The 14-commit v1 rebuild was never a linear patch series; every phase commit touches merged files | Days of conflict replay; loses the proven merge |
| **C. Cherry-pick selected upstream commits** | The fork wants only some features | Dependency bumps (gotd 0.180) and lifecycle refactor cut across many commits | Lowest immediate risk, highest future drift; repeated next merge |

**Recommendation: A**, with these mandatory choices:
1. Adopt upstream `core/lifecycle.go` + `core.go`; re-apply the two fork divergences.
2. Renumber upstream's schema step to `3`.
3. Compose the skip sentinels; keep fork `ErrSkippedLarge` reporting.
4. Merge merge-forward through the fork's batch path; keep watch semantics unchanged.
5. Fix upstream tests for fork constructor arity + Windows path separators.
6. Build the web UI for release; document schema 3 and the new features in `docs/fork/`.

## 8. Unresolved questions

1. Is production currently on the v1 fork (schema 2) or still on v0? A v0 deployment uses the v0→v1 importer instead of the 2→3 upgrade.
2. Does the fork want **all** upstream features (merge-forward, web upload, parser fallback, yt-dlp settings) or a subset?
3. Release target: merge to `main` only, or tag/publish a fork release and rebuild micro/pico images?
4. Should the fork expose merge-forward to watches (the fork's own watch batching), or keep it interactive-only as upstream does?
5. Accept upstream's cancel-hook behavior for queued cancellations, or preserve the fork's hook call?

## Appendix — evidence

- `git merge-tree --write-tree HEAD upstream/main` → 11 conflicted files.
- Trial merge in `D:/tmp/sab-merge-test`; commands and results in §5.
- Upstream commit inventory: `git log --date=short --pretty='%h %ad %s' 9ecb6ca..upstream/main`.
- Fork delta: `git diff --stat 9ecb6ca..HEAD`.
- Schema collision: `database/migration.go` (fork v2) vs upstream v2 (`AutoMigrate(&User{})`).
