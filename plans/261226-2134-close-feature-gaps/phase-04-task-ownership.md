---
phase: 4
title: "Task Ownership"
status: pending
priority: P1
effort: "4d"
dependencies: [1]
---

# Phase 4: Task Ownership (batch E + P0-2)

## Goal

Give every task a durable owner in `users.id` space, bind group prompt callbacks to the original requester, scope bot lists and cancel/retry, and make the API expose `owner_user_id` as an admin view filter.

## Context & evidence

- The queue carries no owner (`pkg/queue/task.go:10-40`); enumeration is process-wide (`pkg/queue/queue.go:160-202`). `TaskRecord` has no owner column (`database/model.go:139-157`); `TaskFilter` has none (`:187-192`).
- `core.AddTaskWithSource` records/enqueues without an owner (`core/core.go:186-233`); `EnqueueExisting` (resume) likewise (`:263-268`).
- `/tasks` is global and cancel/retry trust the callback payload (`client/bot/handlers/tasks.go:148-250`, `cancel_task.go:17-40`).
- The bot creates directlinks/parsed/ytdlp/aria2/telegraph/transfer tasks **from a storage-select callback**, where `userID := update.CallbackQuery.GetUserID()` is the **clicker**; `tcbdata.Add` has no requester field (`add_task.go:37,91-113`, `pkg/tcbdata/data.go:45-73`). Nothing checks clicker == requester.
- Every task type already has `UserID uint` meaning the dedup scope (0 disables dedup; `shortcut/tftask.go:29-32`, `dedup_scope.go:14-21`). Ownership must not reuse it.
- Owner is a Telegram chat id (`settings/owner.go`), while task ownership must be `users.id`; the two spaces may differ (`users.id != chat_id`).
- `EnsureForkSchema` repairs via `forkTables`, whose model list omits `TaskRecord` (`database/db.go:60-72,99-110`); it returns `nil` even when still missing.
- Migrations are irreversible for older binaries (`database/migration.go:84-97`); the updater applies them without a snapshot (`api/update.go:107-145`).

## Files to Create / Modify

- Create: `client/bot/handlers/task_owner.go`, `client/bot/handlers/task_owner_test.go`, `database/task_record_test.go`, `api/tasks_test.go`
- Modify: `pkg/queue/{task.go,queue.go}`, `core/core.go`, `core/resume/resume.go`, `core/retry/retry.go`
- Modify: eight task types (`core/tasks/{tfile,batchtfile,directlinks,parsed,ytdlp,aria2dl,telegraph,transfer}/*task.go`) — constructor takes the owner
- Modify: `database/{model.go,task_record.go,migration.go,db.go}`
- Modify: `client/bot/handlers/{tasks.go,cancel_task.go}`, `pkg/tcbdata/data.go`, `client/bot/handlers/{add_task.go,parse.go,telegraph.go,transfer.go}`, `client/bot/handlers/utils/shortcut/{directlinks.go,parsed.go,ytdlp.go,aria2.go,tphtask.go}`
- Modify: `api/{tasks.go,types.go,update.go}`, `web/ui/src/{types.ts,views/TasksView.vue,components/TaskTable.vue}`

## Tasks & Steps

1. Schema 4: `TaskRecord.OwnerUserID uint` (column `owner_user_id`, indexed), `TaskFilter.OwnerUserID *uint`; bump `CurrentSchemaVersion = 4`. Before applying **any** migration, write an automatic snapshot (`VACUUM INTO` or WAL-checkpointed copy) to `<data>/saveany.db.pre-v<N>`, run `integrity_check`, log the path, and abort if the snapshot fails. Gate both update paths (`GET/POST /api/v1/system/update`, bot `/update`) on the snapshot existing for the pending version.
2. Queue: `Task.OwnerID uint` and `TaskInfo.OwnerID`, copied by both enumerations; keep `NewTask`'s signature and set the field before `Add`.
3. Core: `OwnerInfo` interface next to `DestinationInfo`/`ParamSource`; `AddTaskWithSource` sets `record.OwnerUserID` and the queue owner; `EnqueueExisting(ctx, task, ownerID)` sets it (resume passes `record.OwnerUserID`).
4. Task types: make the owner a **constructor parameter** (compiler-enforced), store `OwnerID`, implement `OwnerUserID()`; keep the existing `UserID` as dedup scope and add a `DedupScope() uint` accessor used only by dedup code. `localupload` remains ownerless (0).
5. Requester binding: add requester `users.id` + chat id to `tcbdata` when the storage prompt is built (`shortcut/message.go:157-166`); on callback, resolve the clicker's `users.id` and reject when it differs from the stored requester (generic failure). Set `OwnerID` from the stored requester, never `CallbackQuery.GetUserID()`.
6. Producers: resolve the sender once per update (`database.GetUserByChatID(ctx, responsibleUserID(update))`) and pass that `users.id` into constructors for directlinks/parsed/ytdlp/aria2/transfer/telegraph; tfile/batchtfile/watch pass their existing `user.ID`. API/upload stay 0.
7. Owner override: `resolveOwnerUserID(ctx)` maps the configured owner chat id (phase 1) to `users.id` once per boot; compare only `users.id`. A disabled/unresolvable owner means no override (documented; ownerless rows then invisible).
8. Bot: filter running/queued by `OwnerID` **after** computing global positions; failed/partial via `TaskFilter.OwnerUserID = &id`; `authorizeTask` allows the recorded owner and the resolved owner, denies foreign/ownerless with the generic message.
9. API: `owner_user_id` in `TaskInfoResponse`; `GET /tasks?owner_user_id=N` (parse presence into `*uint`; `0` selects ownerless). Cancel/retry/delete stay admin-global; document that the filter is a view, not authorization.
10. Retry/resume: retry sets the new task's owner from the original record; resume uses `record.OwnerUserID`. Add tests asserting both.
11. EnsureForkSchema: add `TaskRecord` (and the phase-5 models) to the repair body via a per-model `AutoMigrate`, and return an error when `forkSchemaMissing` is still true after repair. Test dropping the column and booting.
12. UI: show `owner_user_id` in the task table and add an owner filter.
13. Tests: queue owner propagation; AddTaskWithSource persistence; resume/retry; filter and positions; cancel/retry denial; requester != clicker rejection; owner mapping with `users.id != chat_id`; migration 3→4 and repair convergence; API filter/presence semantics.

## Verification

```bash
gofmt -l client core database api pkg
go build ./... && go vet ./...
go test -count=1 ./pkg/queue/... ./core/... ./database/... ./client/bot/handlers/... ./api/...
go test -count=1 -tags=e2e ./e2e/...
cd web/ui && node node_modules/vue-tsc/bin/vue-tsc.js --noEmit
```

## Acceptance Criteria

- [ ] User A's tasks are invisible to B in all `/tasks` views; the resolved owner sees all.
- [ ] A group prompt clicked by a different whitelisted user is rejected and the task (if created) belongs to the requester.
- [ ] Cancel/retry on a foreign task fails generically; positions stay truthful.
- [ ] Resume and retry preserve `owner_user_id`; legacy rows (0) are owner-only.
- [ ] API `?owner_user_id=` distinguishes omitted from `=0`; responses include the field.
- [ ] Schema 3→4 adds the column; a DB stamped 4 without it is repaired or boot fails with an actionable error.
- [ ] A pre-migration snapshot exists before any schema change; the updater refuses to proceed without it.
- [ ] Tests cover `users.id != chat_id` so the owner mapping cannot compare ID spaces.

## Risks & Rollback

- Constructor changes touch every producer; the compiler enforces completeness.
- Ownerless rows are visible only to the resolved owner; with a disabled owner none are visible — documented.
- Schema 4 is unbootable on fork.2; the automatic snapshot is the rollback path, rehearsed in phase 7.
- Rollback: restore the pre-migration snapshot and fork.2; reverting code alone is not sufficient after migration.
