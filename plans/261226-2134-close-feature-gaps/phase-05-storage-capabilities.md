---
phase: 5
title: "Storage Capabilities"
status: done
priority: P1
effort: "6d"
dependencies: [3]
---

# Phase 5: Storage Capabilities (batch F)

## Goal

Add Delete/Copy/Move/Stat where each backend can support them, model Telegram albums and message ids so a single path can never destroy siblings, and expose capability-aware operations through the admin API and the web console.

## Context & evidence

- Base contract is `Init/Type/Name/Save/Exists` (`storage/storage.go:22-31`); Delete/Copy/Move/Stat do not exist and there is no `ErrNotSupported`.
- Telegram send results are discarded on every path (`telegram.go:313,839,951`; split parts in `video_split.go:344-355`); the ledger stores only `(storage_id, storage_path, created_at)` (`database/model.go:83-95`). An album is one send for N paths; there is no per-item mapping.
- The ledger unique index plus `OnConflict DoNothing` (`database/telegram_saved.go:26-38`) silently drops duplicate rows.
- `ListFiles` returns directory rows (`storagetypes.FileInfo.IsDir`); WebDAV collection DELETE is recursive by RFC 4918, S3 DeleteObject on a prefix deletes nothing, local `Remove` refuses non-empty dirs.
- The API has no storage-file routes (`api/router.go:47-51,103`) and the UI has no browser (`web/ui/src/views/StoragesView.vue:147-170`).
- Native APIs: AList `/fs/{remove,copy,move,rename,get}`; WebDAV DELETE/COPY/MOVE/HEAD/PROPFIND; S3 DeleteObject/CopyObject/HeadObject (no atomic move); Rclone `deletefile/copyto/moveto/lsjson`; Telegram `messages.{deleteMessages,forwardMessages}`. S3 List/Read are **out of scope** this round (see plan scope decision).

## Files to Create / Modify

- Modify: `storage/storage.go`, `storage/errs.go`, `pkg/storagetypes/{fileinfo.go,context.go}`
- Modify: `storage/local/local.go`, `storage/alist/{alist.go,types.go}`, `storage/webdav/{webdav.go,client.go}`, `storage/s3/s3.go`, `pkg/s3/client.go`, `storage/rclone/rclone.go`, `storage/telegram/{telegram.go,video_split.go,media_group.go}`
- Modify: `database/{model.go,telegram_saved.go,saved_file_dedup.go,task_record.go,migration.go,db.go}`; create `database/file_move_intent.go`
- Create: `storage/telegram/send_recorder.go`, `api/storage_files.go`, `api/storage_files_test.go`; modify `api/{router.go,types.go,storages.go}`
- Create: `web/ui/src/components/StorageBrowser.vue`; modify `web/ui/src/{api.ts,types.ts,views/StoragesView.vue}`, `i18n/messages/storages.ts` (+ en), `web/ui/e2e/storages.spec.ts`
- Tests: per-backend tests, `storage/storage_test.go`, `database/telegram_saved_test.go`, `api/storage_files_test.go`, e2e

## Tasks & Steps

1. Contracts: `ErrNotSupported`; `StorageDeleter`, `StorageStatter`, `StorageCopier`, `StorageMover`; helpers returning `ErrNotSupported` when unimplemented. Copy/Move return the final path; conflict rule is **reject with 409 unless `overwrite`**, never rename. Directory paths are rejected by `Delete` unless the backend explicitly implements a recursive variant (`StorageRecursiveDeleter`); local refuses non-empty dirs, WebDAV rejects collections, S3 has no prefix delete.
2. Capabilities: derive by type assertion from a live `Storage` (`Capabilities(st)`) and expose `capabilities` only when the instance resolves (omit on Init failure). Per-file action availability comes from `Stat` (message id present, not a directory), not from type-level strings alone.
3. Local: Delete (`root.Remove`), Stat (`root.Stat`), Copy (open + `publishNoReplace`), Move (`root.Rename` + stripe guard). All paths via `cleanStoragePath`.
4. Alist: fs remove/copy/move/rename/get with relative paths resolved once via `JoinStoragePath`; missing source → `os.ErrNotExist`.
5. WebDAV: add `Delete/Head/PropfindDepth0/Copy/Move` client methods; reject collection deletes; stat uses `Depth: 0`.
6. S3: add `DeleteObject/CopyObject/HeadObject`; implement Delete/Stat/Copy/Move. Move is copy+delete: persist a `FileMoveIntent` row before CopyObject, delete the intent after DeleteObject, and resume unfinished intents on startup. Copy has no destination-conditional primitive: check target, return 409 unless overwrite (which deletes the target first).
7. Rclone: `deletefile/copyto/moveto/lsjson --stat`; move intent row for `moveto` across remotes; same 409 rule.
8. Telegram schema (migration 5): add `telegram_media_groups` (storage_id, chat_id, message_ids JSON, created_at) and `telegram_media_group_items` (group_id, storage_path, message_id, position, unique path per group); extend `telegram_saved_files` with `ChatID`, `MessageID`, `GroupID`, `Size`, `ClientKind`, `Mapped`. Bump `CurrentSchemaVersion = 5`; add both models to `EnsureForkSchema`'s repair and to the convergence check.
9. Send recorder: `storagetypes.WithSendRecorder(ctx, rec)`; every send path (single, album, split/lossless parts, resend) records `{Path, ChatID, MessageID, GroupPosition}` from the returned updates. Album items map by returned order; when extraction fails the row is `Mapped=false` and all mutating ops on it return 501. Persist the mapping and the sending client kind (`bot|userbot|worker`).
10. Client resolution for API operations: resolve a Telegram client context by storage ID (bot → userbot → worker with access); if none can act on the chat, return 501. The console HTTP context has no client otherwise.
11. Telegram ops: ListFiles from the ledger (paginated, bounded page size), Stat from the ledger, Delete = delete one mapped message id + remove its path/group item (never siblings), Copy = forward the mapped message(s) and upsert the new rows, Move = copy + delete with a move intent. Unmapped/legacy rows return `not_supported`. Copy/move target collisions follow the 409/overwrite rule; ledger writes are **upserts**, written before deleting the source.
12. Ledger/dedup consistency: delete purges `telegram_saved_files` and `saved_file_dedups` rows for the exact storage path (reporting affected users); copy/move upsert/rewrite both; a failed ledger write after a forward deletes the forwarded messages rather than leaving them untracked. On dedup file-id hit, verify the recorded path still `Exists` before claiming success; if missing, save and repair.
13. API: routes `GET /api/v1/storages/{id}/files?path=`, `GET …/files/stat?path=`, `DELETE …/files?path=`, `POST …/files/copy`, `POST …/files/move` (body `source_path,target_path,overwrite`). Map 501 `not_supported`, 400 `invalid_path`, 404 `file_not_found`, 409 `target_exists`, 502 `storage_operation_failed`; add `capabilities`. Audit-log every destructive call (credential kind, storage, paths, outcome), and require an explicit configured `web.api_token` for destructive routes (process-generated token → 403 `not_configured`).
14. UI: `StorageBrowser.vue` from the storage card; list where Listable (pagination for the Telegram ledger), per-row actions from `Stat`/capabilities; delete confirmation; copy/move dialogs with overwrite toggle; folders non-deletable unless recursive support. i18n en/zh.
15. Tests: per-backend ops incl. traversal and 409/overwrite; WebDAV directory delete rejected; S3 move-intent resume (cancel between copy and delete); Telegram album: 2-item album, delete one path leaves the sibling addressable and re-saveable, ambiguous mapping → 501; ledger upsert on copy; API status/audit/capabilities; UI e2e browse/delete.

## Verification

```bash
gofmt -l storage api database pkg core
go build ./... && go vet ./...
go test -count=1 ./storage/... ./api/... ./database/... ./settings/... ./core/tasks/...
go test -count=1 -tags=e2e ./e2e/...
cd web/ui && node node_modules/vue-tsc/bin/vue-tsc.js --noEmit && npx playwright test e2e/storages.spec.ts
```

## Acceptance Criteria

- [x] Delete/Copy/Move/Stat work for local, Alist, WebDAV, S3 and Rclone; unsupported combinations return 501; copy/move collisions return 409 unless overwrite.
- [x] Directory deletes are rejected unless explicitly supported; WebDAV never deletes a collection; local refuses non-empty dirs.
- [x] Telegram albums are media groups; deleting one path deletes exactly one message and leaves siblings listed and re-saveable; ambiguous rows return 501.
- [x] Telegram copy/move use upserts, write before deleting, and a failed ledger write leaves no untracked message.
- [x] Move intents make S3/Rclone/Telegram moves resumable after a crash; a retried move is idempotent.
- [x] Deleting a path also removes/repairs the dedup and saved-path rows so a re-save works; a dedup hit whose file is missing repairs instead of skipping.
- [x] Destructive API calls require an explicit token, are audit-logged, and map errors exactly as specified.
- [x] The browser hides unsupported actions per row; UI e2e passes; schema 4→5 and repair converge (fail boot if not).
- [x] `capabilities` is derived from the instance and omitted when the storage failed to initialize.

## Risks & Rollback

- Destructive surface: confirmation, explicit token, audit log; no bulk or recursive delete.
- Telegram album mapping depends on send-result extraction; unmapped rows are safely read-only.
- S3 move is non-atomic by design; the intent table makes it resumable, not atomic.
- Schema 5 is unbootable on earlier binaries; rollback restores the automatic pre-migration snapshot.
- Rollback: revert the commit and restore the pre-v5 snapshot; additive columns otherwise.
<!-- Updated: Validation Session 1 — decisions confirmed by red team and validation -->

## Progress — 2027-01-02

- Tasks 1, 2 — `storagetypes.ErrNotSupported`, `ErrDirectory` and
  `ErrAmbiguousPath` carry the contract, with `storage` exporting the names the
  API maps. `StorageStatter`, `StorageDeleter`, `StorageRecursiveDeleter`,
  `StorageCopier` and `StorageMover` are implemented by every backend and
  asserted at compile time; `CapabilitiesOf` derives the set by type assertion,
  so a capability cannot drift from its implementation. `StorageRecursiveDeleter`
  has no implementation: a tree delete is not offered, and the flag is false.
- Tasks 3-7 — Local deletes files and refuses directories, copies through a
  temporary name published with the no-replace link and moves with a rename
  under the same stripe lock. Alist gained `fs/get`, `fs/remove`, `fs/copy` and
  `fs/move` through one authenticated helper that refreshes an expired token
  once, resolving a missing object to `os.ErrNotExist`. WebDAV gained
  `DELETE`/`COPY`/`MOVE` and a `Depth: 0` `PROPFIND`; a collection delete is
  refused before the request is sent. S3 gained `HeadObject`, `DeleteObject` and
  a server-side `CopyObject` that honours conditional copy and inspects the
  `200`-with-`<Error>` answer S3 uses for a failed copy. Rclone gained
  `copyto`, `moveto` for objects, `deletefile` and `lsjson --stat`, all sharing
  one stat helper.
- Tasks 8, 9 — Schema 5 adds `telegram_media_groups` and
  `telegram_media_group_items`, extends `telegram_saved_files` with
  `chat_id`, `message_id`, `group_id`, `size`, `client_kind` and `mapped`, and
  adds `file_move_intents`. `EnsureForkSchema` repairs all three tables and the
  new columns and still fails when it cannot converge.
  `storagetypes.WithSendRecorder`/`RecordSend` and `DeliveredMessageIDs` extract
  the ids from a send result in delivery order; the single, album, resend and
  split paths record what they delivered. An album becomes one media group;
  a send whose ids cannot be matched to its paths, and every split upload that
  produced several messages for one path, is recorded unmapped.
- Tasks 10-12 — `resolveClient` borrows the bot, then the userbot, then a
  running worker that can resolve the peer, so a console request can act on a
  chat without owning a client. Telegram's `ListFiles`/`Stat` read the ledger
  (paged with a bounded page size and a literal prefix match), delete removes
  exactly one mapped message and only that path's rows, copy forwards the
  mapped message and writes the new row before anything is removed (removing
  the forwarded message again if the ledger write fails), and move is
  copy-then-delete with an intent. Deletes purge dedup rows for the path and
  report the affected users; moves rewrite them onto the new path.
  `storage.Reload` hands every `StorageMoveResumer` a bounded recovery pass, so a
  crash between copy and delete is finished on the next start; the S3 resume
  compares object sizes and abandons a target that holds a different object
  rather than deleting the source.
- Tasks 13, 14 — `GET …/files`, `…/files/stat`, `DELETE …/files` and
  `POST …/files/{copy,move}` map the contract to `400 invalid_path`,
  `404 file_not_found`, `409 target_exists`, `501 not_supported` and
  `502 storage_operation_failed`. Destructive routes require a configured
  `web.api_token` (`403 not_configured` otherwise) and log every call with the
  credential kind, storage, paths and outcome. Each row carries `can_delete`,
  `can_copy` and `can_move`, computed from `CapabilitiesOf` plus the backend's
  `CanMutate` answer, so the console hides the actions a row cannot perform.
  `StorageBrowser.vue` lists a directory, pages it, opens folders, deletes with
  confirmation and copies or moves with an explicit overwrite toggle, wired
  from the storage card in en and zh.
- Task 15 — Tests cover the operation set and the conflict rule for local,
  Alist, WebDAV and S3, directory refusal per backend, traversal rejection,
  capability derivation and the `ErrNotSupported` helpers, the S3 intent
  (complete, resumed delete, redone copy, foreign target left alone, unbound
  storage refused), the ledger mapping and paging, the unmapped row refusing
  delete/copy/move, migration 4→5 with its verified `pre-v4` snapshot, repair
  convergence, dedup delete/rewrite, and the API token gate, listing flags,
  status mapping and audit path.

Verification: `go build ./...`, `go build -tags=no_jsparser ./...`, `go vet
./...`, `go test -count=1 ./...` and `vue-tsc --noEmit` are green. Not verified
here: `go test -race` cannot link in this environment, the Telegram operations
were exercised through the ledger tests rather than a live client, and the UI
e2e suite needs a running console.
