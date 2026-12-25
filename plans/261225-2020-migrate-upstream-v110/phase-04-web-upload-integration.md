---
title: "Phase 4: Web Upload Integration"
status: todo
phase: 4
priority: P1
effort: "6h"
dependencies: [phase-01-start]
---

# Phase 4: Web Upload Integration

## Overview

Wire upstream's web local-upload feature into the fork: `POST /api/v1/uploads`, staging lifecycle, the `upload` task type, resume after restart, cancellation cleanup, `web.max_upload_size_mb`, and the web UI. The upload path must respect the fork's API auth, storage-by-ID resolution, Telegram topic/ledger behavior, and the locked rule that API-created work has no user-scoped dedup.

## Key Insights

- Upstream `api/uploads.go` streams the raw body to `<Temp.BasePath>/web-upload/<taskID>/payload`, then creates an `upload` task; the task uploads with `RequireUpload: true` so a Telegram `skip_large` becomes a failure instead of a false success.
- `api/factory.go` adds `ResolveUploadTarget(storageID)` (validates the storage before consuming the body; returns `ErrClientUnavailable` when a Telegram target has no client) and `CreateUploadTask(...)`. `registerAndEnqueueTask` skips `EnrichTaskRecord` for upload tasks.
- `core/tasks/localupload` verifies the staged file size, emits progress, calls `upload.SaveFileWithPath`, and returns the actual path. `core/lifecycle.go` calls `CleanupTaskArtifacts` on terminal/cancel; `core/resume` rebuilds upload tasks from `taskspec.Upload`.
- `common/upload` gained `SaveFileWithPath`, `RequireUpload`, and `storagetypes.ErrUploadSkipped`; the fork's `ErrSkippedLarge` composition is Phase 2's responsibility.
- Fork constraints: API tasks run with `userID = 0` (dedup off), web auth already rate-limits token login and requires CSRF for cookie sessions, and storage resolution uses the database record ID. The upload task must not write the dedup ledger or Telegram saved-path ledger beyond what the storage itself records on success.
- UI: `web/ui/src/components/TaskForm.vue` gains the upload form; `api.ts` gains the endpoint; the build output is `web/dist` (untracked), produced by the main Dockerfile or `pnpm run build`.

## Files to Create / Modify

- Verify/modify: `api/uploads.go`, `api/router.go`, `api/factory.go`, `api/progress.go` (upload task types/delete cleanup are verified read-only via `api/tasks.go`)
- Verify/modify: `common/upload/staging.go`, `core/tasks/localupload/{task,execute,params,results}.go`
- Read-only (owned by Phase 2): `common/upload/upload.go`, `core/resume/resume.go`, `core/lifecycle.go`, `api/tasks.go`. Report defects as findings; do not edit them in this phase.
- Modify: `pkg/taskspec/taskspec.go` (`Upload`), `pkg/enums/tasktype/{tasktype.go,tasktype_enum.go}` (generated already includes `upload`)
- Modify: `config/config.go` (`web.max_upload_size_mb`), `settings/{legacy.go,settings.go}` (default + validation), `web/ui/src/settingsFields.ts`, i18n
- Modify: `web/ui/src/components/TaskForm.vue`, `web/ui/src/api.ts`, `web/ui/src/types.ts`, `web/ui/src/i18n/messages/tasks.ts`
- Tests: `api/uploads_test.go`, `common/upload/staging_test.go`, `core/tasks/localupload/task_test.go` (upstream), plus fork cases

## Tasks & Steps

1. Review `api/uploads.go` against the fork:
   - `storage_id` required, `filename` reduced by `fsutil.SafeBaseName`, `path` cleaned and rejected if absolute/`..`, `overwrite` parsed strictly.
   - `Content-Length > max` rejected early; body read through `http.MaxBytesReader`; idle timeout 30s; incomplete body → 400; ENOSPC → 507.
   - On any receive failure, staging is removed (defer with `keepStaging=false`).
   - `X-Webhook-URL` forwarded to the task response/webhook; fork webhook payload unchanged.
2. Review `api/factory.go`:
   - `ResolveUploadTarget` returns `ErrClientUnavailable` for Telegram without a client → 503.
   - `CreateUploadTask` creates `localupload.NewTask`, registers the record with `TaskTypeUpload`, target name/path, and enqueues.
   - `registerAndEnqueueTask` skips `EnrichTaskRecord` for uploads (the task already carries the path).
   - API tasks carry `userID = 0`; dedup/ledger rows must not be written for uploads unless a storage records its own save (Telegram ledger on success is acceptable).
3. Verify `core/tasks/localupload`:
   - Staged file must exist, be regular, and match `Size`.
   - `SaveFileWithPath` with `Overwrite`, `Retries`, `RequireUpload: true`; progress emitted with total/uploaded; final path stored in the task record.
   - `TaskParams()` persists `taskspec.Upload` including `StagingRoot` so a restart resumes the staged file.
4. Verify (read-only) `core/resume` upload rebuild: decode `taskspec.Upload`, resolve storage by ID (fallback name), attach Telegram client when needed, `localupload.NewTask(...)`. A missing staging file must fail the task on resume, not panic. Phase 1 wrote this case; if it is wrong, report it to Phase 2 rather than editing.
5. Verify (read-only) lifecycle cleanup:
   - `CleanupTaskArtifacts` removes the staging dir for upload tasks on completion/failure/cancel.
   - `api/tasks.go` delete on a cancelled-but-running upload returns 409 until the worker finishes; then delete removes artifacts.
   - `app/cleanup.go`'s Tgfiles cleaner must not touch upload staging (type dispatch).
6. Config/settings:
   - `web.max_upload_size_mb` default 4096; `settings.Load` clamps `<1` to the default; `validateGroup(GroupWeb)` rejects `<1`; legacy import writes the default.
   - Web UI settings field + i18n; `TaskForm` upload flow (file picker, storage, path, overwrite) and progress/dismissal.
7. Build the UI and verify the endpoint end to end. The upload e2e is runnable because Phase 1 already made `TestUploadTask` Windows-portable:
   ```bash
   pnpm --dir web/ui install --frozen-lockfile
   pnpm --dir web/ui run build
   ```
   Use a temporary data dir and a local storage; `curl -X POST "/api/v1/uploads?storage_id=...&path=uploads&filename=..." --data-binary @file`.
8. Tests:
   - Upstream `uploads_test.go`: validation errors, staging cleanup on failure, size limit.
   - Fork: upload to local storage with a conflicting name returns the actual `_1` path; upload to Telegram storage uses the forum topic and records the ledger; `SkipLarge` required upload fails; cancel mid-upload cleans staging; restart with a staged file resumes and completes.
   - Path traversal (`../`, absolute, empty), size mismatch, `max_upload_size_mb` validation.
   - API token/cookie auth: unauthenticated 401; CSRF required for cookie upload; token accepted.
9. Confirm `web/dist` is generated for local tests but not committed (check `.gitignore`); the main Dockerfile builds it. Phase 4 does not edit the Phase 2 lifecycle/resume/upload files.

## Todo

- [ ] Review upload API validation/auth
- [ ] Verify factory target resolution + enqueue
- [ ] Verify localupload size/progress/params
- [ ] Verify (read-only) resume rebuild + missing staging failure
- [ ] Verify (read-only) staging cleanup on terminal/cancel/delete
- [ ] Verify Tgfiles cleaner does not touch uploads
- [ ] Config default/validation + web settings
- [ ] Build web UI + manual curl e2e
- [ ] Add fork upload tests (dedup off, topic, SkipLarge, cancel, resume, traversal)
- [ ] Verify auth/CSRF

## Verification

```bash
go test ./api/... ./common/upload/... ./core/tasks/localupload/...
go test -tags=e2e ./e2e -run TestUploadTask
pnpm --dir web/ui run build
```

- `POST /api/v1/uploads` with a 1 MiB file returns 201; `GET /api/v1/tasks/{id}` shows `upload` completed with the final path.
- Cancelling during upload leaves no `web-upload/<taskID>` directory.
- A Telegram target with `skip_large` and a size over the limit returns a failed task, not completed.
- UI upload dialog completes and the task appears in the tasks view.

## Risks

- **Staging disk space:** uploads stage under `Temp.BasePath`; a small `/tmp` in micro/pico can fill. Document and surface 507; do not add a new config knob.
- **Resume semantics:** the staged payload path is persisted; deleting the data dir between restart and resume fails the task. Accepted; the error must be clear.
- **Auth surface:** raw-body upload bypasses JSON middleware; verify the auth middleware still runs and `http.MaxBytesReader` does not conflict with `ResponseController` deadlines.
- **Ledger/dedup:** an upload to Telegram writes the saved-path ledger on success; that is storage bookkeeping, not user dedup. Do not add `SavedFileDedup` rows for `userID = 0`.

## Success Criteria

- The upload endpoint, task type, staging cleanup, resume, config, and UI work end to end.
- No Phase 2-owned file is modified in this phase; any defect is reported and handled by Phase 2.
- No dedup rows are written for API uploads; Telegram ledger/topic behavior is preserved.
- Targeted tests and the upload e2e pass.
