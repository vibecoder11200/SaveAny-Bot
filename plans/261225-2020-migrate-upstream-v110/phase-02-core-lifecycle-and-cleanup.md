---
title: "Phase 2: Core Lifecycle & Cleanup"
status: todo
phase: 2
priority: P1
effort: "6h"
dependencies: [phase-01-start]
---

# Phase 2: Core Lifecycle & Cleanup

## Overview

Make the adopted upstream lifecycle correct for the fork: conditional status transitions, atomic item/metadata writes, cancellation serialized with publication, upload staging cleanup, and Tgfiles relay/cache cleanup. Fix upstream's new tests for the fork's constructor signatures, unify the skip-sentinel behavior in the shared upload path, and prove that dedup/ledger rows are never written for cancelled tasks.

## Key Insights

- Upstream `core/lifecycle.go` uses `database.TransitionTaskRecord` (`queued→running`) and `database.FinishTaskRecord` (`running→terminal`, items + metadata in one transaction). The worker returns on `queue.ErrQueueClosed`.
- `core.CancelTask` returns `core.ErrTaskNotActive` when the record is terminal; `api/tasks.go` maps it to HTTP 409. The fork's previous `CancelTask` is gone.
- `core.RegisterArtifactCleaner(tasktype.TaskTypeTgfiles, cleanupTGFilesArtifacts)` is wired in `app/app.go` before `core.Run`. `app/cleanup.go` re-derives cache paths from `taskspec.TGFile.Items[].ID` and `record.TaskID` for single-item legacy rows.
- `common/tdler.CleanupCache` removes the cache file, `.part`, the part resume state, and the relay resume state. The fork's `common/tdler/resume.go` uses the same `ResumeStatePath` naming; verify `relay.ResumeStatePath(cachePath)` matches.
- The fork's `storage/telegram` returns `storagetypes.ErrSkippedLarge` for a configured SkipLarge; `common/upload.Save` special-cases only `ErrUploadSkipped`, so a CLI upload with SkipLarge retries needlessly.
- Upstream's `app/cleanup_test.go` calls `tfile.NewTGFileTask`/`batchtfile.NewBatchTGFileTask` without the fork's `userID` argument (`app/cleanup_test.go:143,203,348`). `storage/telegram/upload_limit_test.go:57` asserts the old "skip = nil" behavior.

## Files to Create / Modify

- Modify: `core/core.go`, `core/lifecycle.go`, `core/resume/resume.go`, `app/cleanup.go`, `app/app.go`, `common/tdler/download_cache.go`, `client/relay/state.go`, `client/relay/download.go`
- Modify: `common/upload/upload.go` (skip sentinel retry policy), `api/tasks.go` (cancel/delete mapping)
- Run tests: `app/cleanup_test.go`, `storage/telegram/upload_limit_test.go`, `database/migration_test.go` (Phase 1 cases), plus new `core` tests as needed
- Verify: `core/tasks/tfile/execute.go`, `core/tasks/batchtfile/execute.go`, `database/saved_file_dedup.go`, `pkg/storagetypes/context.go`, `pkg/queue/task.go`

## Tasks & Steps

1. Run the Phase 1 DB tests (`go test ./database/ -run 'TestMigration|TestEnsureFork'`) and verify both directions: fork v2 → v3 adds `merge_forward`; upstream v1.1.0 shape → `EnsureForkSchema` creates the fork tables/columns/indexes.
2. Read the merged `core/lifecycle.go` end to end. Confirm:
   - `runTask` starts only from `queued`; `FinishTaskRecord` is transactional; cancelled-after-finish detection re-writes items as cancelled.
   - `CancelTask` uses `task.RunExclusive(cancel)` when the task exists and re-checks the queue after persisting cancellation.
   - `cleanupTerminalTask` runs for uploads and any cancelled terminal status; `CleanupTaskArtifacts` dispatches the registered cleaner.
   - `worker` releases the semaphore before returning on a closed queue.
2b. Verify the fork's `AddTaskWithSource` record retention survives: add/extend a `core` test where `initQueue()` is closed and `AddTaskWithSource` returns `queue.ErrQueueClosed`, then `GetTaskRecord` still finds the row. Restart/recovery must enqueue it.
3. Verify `StartTime`: `Run` sets it; `client/bot/handlers/status.go` uptime is non-zero in a test or manual run.
4. **Cancellation cleanup:** run upstream's `app/cleanup_test.go` after fixing constructor arity (`..., nil, 0`). Add a fork-specific case: a tgfile task with a persisted `taskspec.TGFile` (batch) and a nil in-memory task cleans every item's cache path via `tdler.CachePath(item.ID, item.Name)`.
5. **Skip sentinel:** in `common/upload/upload.go`, treat `storagetypes.ErrSkippedLarge` like `ErrUploadSkipped`/`context.Canceled` (return immediately, no retry). Keep the Telegram `UploadRequired` branch returning `ErrUploadSkipped`. Update `storage/telegram/upload_limit_test.go:57` to expect `ErrSkippedLarge` for the legacy policy and `ErrUploadSkipped` for the required context.
6. Ensure `core/tasks/tfile/execute.go` and `batchtfile/execute.go` still treat `ErrSkippedLarge` as a skipped item (not failed) and never record dedup/ledger rows for it. Check the dedup record calls are after a successful save.
7. Confirm `app.Start` order: `core.RegisterArtifactCleaner(...)` before `core.Run(...)`, and the fork's watch catch-up goroutine is unaffected.
8. Check `core/resume/resume.go` calls `core.CleanupTaskArtifacts` after `TransitionTaskRecord` for already-done/failed tasks; verify fork's `UserID` rebuilds still compile and dedup stays scoped.
9. Check `api/tasks.go` delete/cancel handlers against upstream's `ErrTaskNotActive` and `IsTaskRunning` guard; ensure the fork's `/tasks` positions don't depend on removed fields.
10. **Interrupted-cancellation cleanup (red-team #7):** after `qe.Done(qtask.ID)` in `worker`, re-read the record with `context.WithoutCancel(ctx)` and call `cleanupTerminalTask` when it is terminal. This closes the window where `runTask` writes `Queued`, `CancelTask` transitions `Queued→Cancelled` while `IsRunning` is still true (skipping cleanup), and the worker returns. Add a test that simulates this window and asserts upload staging / tgfile cache cleanup.
11. Remove any now-dead code introduced by the merge (duplicate helpers, unused error branches).

## Todo

- [ ] Run DB migration/adoption tests
- [ ] Audit merged lifecycle semantics
- [ ] Test ErrQueueClosed record retention
- [ ] Test StartTime
- [ ] Fix app cleanup test constructor arity
- [ ] Verify tgfile cleanup for single + batch
- [ ] Unify skip sentinel retry policy
- [ ] Update upload_limit_test expectations
- [ ] Verify skipped items never write dedup/ledger
- [ ] Verify app.Start ordering
- [ ] Verify resume cleanup + UserID
- [ ] Verify API cancel/delete mapping
- [ ] Fix interrupted-cancel cleanup window + test
- [ ] Run DB tests (v3 column + upstream-v2 adoption)
- [ ] Remove dead code

## Verification

```bash
go test ./core/... ./app/... ./common/tdler/... ./common/upload/... ./storage/telegram/... ./database/...
go vet ./...
```

- A cancelled running tgfile task deletes its relay message and cache (`app/cleanup_test.go`).
- A queued cancellation does not run the TaskCancel hook; it cleans artifacts (accepted decision).
- A cancellation arriving in the interrupted→Queued window still cleans upload staging / tgfile cache after the worker's `Done`.
- An upload with a required Telegram target and `SkipLarge` returns `ErrUploadSkipped`; a normal skip returns `ErrSkippedLarge` without retries.

## Risks

- **Cancellation vs publication race:** `RunExclusive` serializes `CancelTask` with `storagetypes.Publish`. Any fork storage path that writes after a successful upload without `Publish` can still publish past cancellation; verify only local storage uses `Publish` (upstream design) and the Telegram ledger write is idempotent.
- **Relay cleanup without a client:** `CleanupResumeStateAny` falls back to active clients; if none, it logs and leaves the message. Accepted (no client at shutdown).
- **Dedup rows on cancel:** if a task records a save before the cancellation is observed, the row remains. Verify the record call sits after the storage save; do not add rollback machinery.
- **Post-Done cleanup must be idempotent:** it runs after normal completion too; `RemoveAll`/`os.Remove` must tolerate missing paths, and it must not delete a resumed task's staging while another worker is using it (task IDs are unique; Done means no worker owns it).

## Success Criteria

- Upstream lifecycle tests + fork-specific retention/cleanup/skip tests pass.
- `go vet ./...` passes.
- No `database.ReplaceTaskItems`/`ReplaceTaskItemMetadata` references remain outside the merged lifecycle helpers.
- DB migration tests pass in both directions; interrupted-cancel cleanup test passes.
