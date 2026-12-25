---
title: "Phase 1: Merge & Conflict Resolution"
status: todo
phase: 1
priority: P1
effort: "9h"
dependencies: []
---

# Phase 1: Merge & Conflict Resolution

## Overview

Create `migrate/upstream-v1.1.0` from `main` and merge `upstream/main` (`e9d5a93`, `v1.1.0`). Resolve the 11 conflicted files with the decisions proven in the trial merge, adopt the upstream core lifecycle while re-applying the fork's two divergences, renumber the schema to v3, and leave the tree compiling and vetting. Tests are deliberately deferred to Phases 2–6.

## Key Insights

- Last merged upstream: `9ecb6ca` (`v1.0.0-beta.9`). Upstream tip: `e9d5a93` (`v1.1.0`). Trial merge evidence: `reports/researcher-261226-upstream-drift-beta9-to-v1.1.0.md`; scratch tree `D:/tmp/sab-merge-test` (reference only).
- `git merge-tree --write-tree HEAD upstream/main` lists exactly 11 conflicted files: `api/types.go`, `api/users.go`, `client/bot/handlers/utils/shortcut/tftask.go`, `client/bot/handlers/watch.go`, `common/tdler/download_cache.go`, `core/core.go`, `core/resume/resume.go`, `database/migration.go`, `go.mod`, `go.sum`, `storage/telegram/telegram.go`.
- Upstream's `core/lifecycle.go` replaces the worker's inline record handling (`core/core.go` old lines 64–191). Keeping the fork's `core.go` produces `CancelTask redeclared`, `artifactCleanerFor undefined`, and `database.ReplaceTaskItems undefined` against the merged tree (reproduced in the trial).
- Upstream uses schema `2` for `users.merge_forward` (`database/migration.go`), but the fork's production DB is already at `2` for fork tables. Upstream's step must become `3`; otherwise GORM never adds `merge_forward` to existing fork DBs.
- The fork's `client/relay/download.go` is untouched except `relayFile.FileUniqueID()`; upstream's relay/tdler cleanup applies cleanly.

## Files to Create / Modify

- Create: branch `migrate/upstream-v1.1.0`; merge commit
- Modify: `core/core.go`, `core/lifecycle.go` (new from upstream), `core/resume/resume.go`, `database/migration.go`, `database/db.go`, `database/migration_test.go`, `storage/telegram/telegram.go`, `client/bot/handlers/utils/shortcut/tftask.go`, `client/bot/handlers/watch.go`, `api/types.go`, `api/users.go`, `common/tdler/download_cache.go`, `go.mod`, `go.sum`
- Modify: `e2e/task_test.go` (Windows path + cleanup portability)
- Verify: `database/model.go`, `pkg/taskspec/taskspec.go`, `pkg/tcbdata` (auto-merged), `app/app.go`, `api/factory.go`, `client/bot/handlers/media*.go` (auto-merged upstream)

## Tasks & Steps

1. `git switch -c migrate/upstream-v1.1.0 main`; `git merge --no-ff upstream/main`. Record the merge parents in the commit body.
2. **Core lifecycle:** take `upstream/main:core/core.go` and `core/lifecycle.go` wholesale, then re-apply:
   - `coreStartTime`/`StartTime()` and `coreStartTime = time.Now()` at the top of `Run` (used by `client/bot/handlers/status.go:36`).
   - In `AddTaskWithSource`: log + emit sink event + return `persist task record for %s: %w` when `CreateTaskRecord` fails; keep the TaskRecord when `initQueue().Add` returns `queue.ErrQueueClosed` (fork divergence comment preserved); delete it otherwise.
3. **Schema:** keep `{version: 2, up: forkTables}`; renumber upstream's step to `{version: 3, up: func(tx *gorm.DB) error { return tx.AutoMigrate(&User{}) }}`; set `CurrentSchemaVersion = 3`; update the comment to explain the fork-claimed v2.
3b. **Upstream-DB adoption (red-team #2):** add `EnsureForkSchema(ctx)` in `database/db.go`, called after `migrate` and before `EnsureWatchChatUniqueIndex`. It probes for `saved_file_dedups`, `telegram_saved_files`, the fork `watch_chats`/`users` columns, and the partial indexes; when anything is missing it runs `forkTables` (AutoMigrate + `CREATE ... IF NOT EXISTS`) idempotently. An upstream v1.1.0 DB stamped at schema 2 (with `merge_forward`, without fork tables) must boot and gain the fork schema instead of failing in `EnsureWatchChatUniqueIndex`.
3c. **Migration + adoption tests (red-team #9):** in `database/migration_test.go`, add (a) a v2-shaped DB with `merge_forward` absent, stamp `version=2`, insert a user, run `migrate`, assert the column exists and the row survived; (b) an upstream v1.1.0-shaped DB (rows 1,2; `merge_forward` present; no fork tables/columns), boot through `Init`, assert fork tables/columns/indexes exist and `GetUserByChatID` works.
4. **Telegram skip composition:** in `storage/telegram/telegram.go`, use `skipsByPolicy(tctx, size)`; inside it, when `storagetypes.UploadRequired(ctx)` return `ErrUploadSkipped` with the size/limit message, else log and return `ErrSkippedLarge`. Keep the fork's `sendBuilder` wrapper for forum topics, but pass `ctx` (not `tctx`) to `Media`/`Album` in `splitUpload` and the zip path.
5. **Batch path:** in `tftask.go`, keep the fork's creation-time dedup pre-check first; then upstream's `groupId`/`useMergedDir`/`useAlbumDir` branch with `matchedDirPath.Resolve(dirPath)`; keep the fork's `conflictutil.ResolveStrategy`, `ApplyAlbumCaptions`, and `user.ID` threading.
6. **Watch:** keep the fork's current `client/bot/handlers/watch.go` (ours) — the upstream hunk is the old inline loop, superseded by the fork's shared intake.
7. **Resume:** keep the fork's per-task `UserID` assignments; add upstream's `tasktype.TaskTypeUpload` rebuild case (imports `localupload`, reads `taskspec.Upload`, resolves storage, attaches Telegram client).
8. **API user fields:** keep both `media_filter` and `merge_forward` in `UserResponse` and `UserPatch`; keep the `mediafilter` validation and add upstream's `merge_forward` assignment.
9. **tdler:** keep both import sets (`dlutil` for the fork meter, `fsutil`/`config` for upstream `CachePath`); keep the fork's `meter *dlutil.FloodWaitMeter` parameter and add upstream's `CachePath`/`CleanupCache`.
10. **go.mod/go.sum:** take upstream's dependency set, append `tool github.com/abice/go-enum`, run `go mod tidy`. Do not hand-merge versions.
11. `gofmt -w` every changed Go file; `go build ./...`; `go vet ./...`. Resolve any compile errors without running the full test suite yet.
12. **Windows e2e portability (red-team #4):** in `e2e/task_test.go`, normalize local-storage paths with `filepath.ToSlash` in `TestUploadTask` and add cleanup-on-failure for created tasks so a failure cannot poison `TestDirectLinksTask`'s `Total == 1` assertion. This replaces Phase 6's edit ownership; Phase 6 only runs the matrix.
13. Delete the scratch worktree `D:/tmp/sab-merge-test` only after the in-repo merge compiles (keep it until then for diff reference).

## Todo

- [ ] Create branch and merge upstream/main
- [ ] Adopt upstream core.go + lifecycle.go; re-apply StartTime and ErrQueueClosed retention
- [ ] Renumber schema and bump CurrentSchemaVersion to 3
- [ ] Compose Telegram skip sentinels and keep sendBuilder + ctx
- [ ] Merge tftask dedup + merge-forward branch logic
- [ ] Keep fork watch.go
- [ ] Merge resume UserID + upload rebuild case
- [ ] Merge API user fields
- [ ] Merge tdler imports + fork meter parameter
- [ ] go.mod upstream deps + tool directive + tidy
- [ ] Add EnsureForkSchema + upstream-v2 adoption test
- [ ] Add v2→v3 migration test (column absent, row survives)
- [ ] Apply Windows e2e path + cleanup fix
- [ ] gofmt, build, vet pass
- [ ] Remove scratch worktree

## Verification

```bash
git log -1 --format='%P'         # merge commit has two parents
go build ./...
go vet ./...
go test ./database/ -run 'TestMigration|TestEnsureFork'
go test -tags=e2e ./e2e -run TestUploadTask
```

- No conflict markers remain: `git grep -n '^<<<<<<<'` returns nothing.
- `git diff --stat 9ecb6ca..HEAD` includes the upstream changes and the fork delta; no file accidentally reverted to an older side.

## Risks

- **Lifecycle adoption can silently change queued-cancel behavior.** Accepted by decision: upstream behavior is authoritative; Phase 2 tests it.
- **`go mod tidy` may reclassify direct/indirect deps.** Expected; verify `tool` survives and `x/sys` stays direct (fork's `disk_free_*` imports).
- **Auto-merged files can be semantically wrong without markers** (especially `app/app.go`, `api/factory.go`, `client/bot/handlers/media_group.go`). Phase 1 only compiles; Phases 2–5 verify behavior.
- **EnsureForkSchema must be truly idempotent** on every boot and must not reorder the v1 baseline. It runs after `migrate`, never inside the version loop, and only creates missing objects (`AutoMigrate`, `IF NOT EXISTS`).

## Success Criteria

- Branch exists with a single merge commit of `upstream/main`.
- `go build ./...` and `go vet ./...` pass.
- The 11 conflicts are resolved per the table above, with fork divergences commented at the call site.
- `CurrentSchemaVersion == 3` and migrations contain v1 baseline, v2 fork tables, v3 upstream user column.
- An upstream v1.1.0-shaped DB boots, gains fork tables/columns, and passes a user read.
- `e2e/task_test.go` is Windows-portable and cleans up created tasks.
