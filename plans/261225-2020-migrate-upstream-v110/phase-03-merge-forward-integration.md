---
title: "Phase 3: Merge-Forward Integration"
status: todo
phase: 3
priority: P1
effort: "6h"
dependencies: [phase-01-start]
---

# Phase 3: Merge-Forward Integration

## Overview

Make upstream's per-user merge-forward mode work through the fork's batch path: persisted `users.merge_forward`, `/config` + web toggle + API, timed media buffering, synthetic batch creation with per-file rule resolution, merged subdirectory naming, dedup/SkipLarge/captions/conflict handling, and correct callback-data flow. Watch batching stays exactly as it is; merge-forward is interactive-only.

## Key Insights

- Upstream's `MediaGroupHandler` (`client/bot/handlers/media_group.go`) keys buffers by `(chatID, userID, groupID)`; merge-forward uses `groupID = 0` and a `merged` map so every media message in the window joins one synthetic batch.
- `handleGroupMediaMessage` gained a `mergeBatch` parameter; `media.go` and the silent handler call it for every media message when `userDB.MergeForward` is true, before checking `GroupedID`.
- `CreateAndAddBatchTGFileTaskWithEdit` is now a wrapper over `CreateAndAddBatchTGFileTaskWithOptions` (`client/bot/handlers/utils/shortcut/tftask.go`). `BatchTaskOptions{MergeBatch}` survives the storage-selection and conflict-strategy callbacks via `tcbdata.Add.MergeBatch`.
- Rules: `ruleutil.WithTreatAsAlbum(mergeBatch)` makes `IS-ALBUM` rules match merged batches; `MatchedDirPath.Resolve(dirPath)` prevents the literal `NEW-FOR-ALBUM` path. `useMergedDir` applies when the batch is merged and the rule did not supply a concrete directory.
- Fork divergence to preserve: the creation-time dedup pre-check (`DedupSkipAtCreation`), `conflictutil.ResolveStrategy`, `mediautil.ApplyAlbumCaptions`, and `user.ID` on the task.
- Watch does not consult `MergeForward`; its own `watchMediaGroupMgr` buffer and `processWatchMediaGroup` remain the only watch batch path (`client/bot/handlers/watch.go:688-706, 906-1040`). This is a locked decision, not an oversight.

## Files to Create / Modify

- Modify: `database/model.go` (`MergeForward bool`), `database/migration.go` (v3, Phase 1)
- Modify: `api/types.go`, `api/users.go` (`merge_forward` response/patch)
- Modify: `client/bot/handlers/media.go`, `media_group.go`, `config.go`, `add_task.go`
- Modify: `client/bot/handlers/utils/shortcut/tftask.go`, `client/bot/handlers/utils/ruleutil/rule.go`
- Modify: `client/bot/handlers/utils/msgelem/storage.go` (copy `MergeBatch` into the rebuilt `tcbdata.Add`)
- Modify: `pkg/tcbdata/data.go`, `common/i18n/{i18nk/keys.go,locale/en.yaml,locale/zh-Hans.yaml}`
- Modify: `web/ui/src/views/UsersView.vue`, `web/ui/src/types.ts`, `web/ui/src/i18n/messages/users.ts`
- Tests: `client/bot/handlers/media_group_test.go`, `client/bot/handlers/utils/shortcut/tftask_test.go` (upstream), plus fork-specific cases

## Tasks & Steps

1. Verify the auto-merged `media_group.go`:
   - `effectiveTimeout` uses `timeoutOverride` or `config.C().Telegram.MediaGroupTimeout` (min 1s).
   - `groups`, `merged`, `timers` maps are cleaned in `processMediaGroup`; the timer callback captures the correct `update`/`ctx`.
   - `len(items)==1` saves a plain file; `>1` calls `CreateAndAddBatchTGFileTaskWithOptions` with `MergeBatch: merged`.
   - Storage-selection keyboard carries `AsBatch` and `MergeBatch`.
2. Verify `tftask.go` after the Phase 1 resolution:
   - Dedup pre-check runs before dedup/conflict logic (skip file adds to `skipped`, no task element).
   - `ruleMatched, storName, matchedDirPath := applyRule(file)`; `applyRule` passes `WithTreatAsAlbum(mergeBatch)`.
   - `useMergedDir := mergeBatch && (!ruleMatched || matchedDirPath == "" || matchedDirPath.NeedNewForAlbum())`; `useAlbumDir := matchedDirPath.NeedNewForAlbum() && isGroup && groupId != 0`.
   - Non-album path uses `matchedDirPath.Resolve(dirPath)`.
   - Merged bucket uses key `0`; album bucket uses `groupId`; album dir is the first file's stem, with `"album"` fallback.
   - Conflict prompt receives `mergeBatch` and re-creates with options.
3. **Fix the storage-picker drop (red-team #1):** `BuildAddSelectStorageKeyboard` rebuilds `tcbdata.Add` field-by-field and omits `MergeBatch`. Add `MergeBatch: adddata.MergeBatch` to the literal in `client/bot/handlers/utils/msgelem/storage.go`. Then verify `add_task.go` passes it to `BatchTaskOptions`; the conflict-strategy path already clones the full `Add`, which is why the asymmetry was invisible.
4. Verify `config.go`: the "Merge forwards" button toggles `user.MergeForward` and re-renders the menu; i18n keys exist in en/zh.
5. Verify API: `UserResponse.MergeForward` (no omitempty) and `UserPatch.MergeForward`; `applyUserPatch` sets it; web `UsersView` toggle posts the patch. Keep `media_filter` behavior unchanged.
6. Verify default: new users have `MergeForward=false`; migration v3 adds the column with zero value; no config default enables it.
7. **Watch guard:** grep `MergeForward` under `client/bot/handlers/watch.go`; expect zero references. Add a comment in `watch.go` or `docs/fork/watch.md` stating merge-forward is interactive-only and watch batching remains per-album.
8. Tests (fork-specific):
   - MergeForward ON, 3 messages with distinct `GroupedID`s inside the timeout → one task, 3 items, paths under one new subdirectory; `MergeBatch` reached the task.
   - MergeForward ON, one message → plain single save (no extra directory).
   - MergeForward OFF → existing behavior (grouped → album; single → single).
   - Rule `IS-ALBUM true <storage> NEW-FOR-ALBUM` routes a merged batch to the rule storage and one new dir.
   - Dedup pre-check drops a known file from a merged batch and reports it in `skipped`.
   - SkipLarge item in a merged batch is marked skipped, not failed.
   - Silent-mode merged batch keeps `dirutil.PathFromContext`.
   - Callback path: call `BuildAddSelectStorageKeyboard` with `MergeBatch=true`, read the cached `tcbdata.Add` via `cache.Get`, and assert the flag survives; then run `handleAddCallback`'s batch branch and assert `BatchTaskOptions.MergeBatch` reaches the task. Do not test only the direct `WithOptions` constructor (that is the false assurance the red-team found).
9. Run upstream's `media_group_test.go` and `tftask_test.go`; adapt only where the fork's constructors/semantics require it.

## Todo

- [ ] Verify media_group merge buffering and cleanup
- [ ] Verify tftask merged/album branch + dedup
- [ ] Fix `msgelem/storage.go` MergeBatch copy
- [ ] Verify add_task MergeBatch callback flow with a keyboard round-trip
- [ ] Verify config toggle + i18n
- [ ] Verify API + web Users toggle
- [ ] Verify default off + migration
- [ ] Assert watch has no MergeForward dependency
- [ ] Add merged-batch tests (3 files, single, rules, dedup, SkipLarge, silent)
- [ ] Run upstream media/tftask tests

## Verification

```bash
go test ./client/bot/... ./pkg/tcbdata/... ./api/... 
go build ./...
```

- A manual `/config` toggle shows the state; a web `PATCH /api/v1/users/{id}` with `merge_forward` persists after reload.
- The storage-picker round trip preserves `MergeBatch` (test through `BuildAddSelectStorageKeyboard`, not only `WithOptions`).
- A merged batch creates one task record with N items; the creation message shows skipped names; `GET /api/v1/tasks/{id}` lists the items.
- Watch e2e (`./e2e/telegram -run Watch`) is unchanged and passes.

## Risks

- **Timer/flush lifetime:** `processMediaGroup` uses the `*ext.Context` captured at the first message; a long window can outlive the update. Upstream behavior; do not add a new mechanism unless a test proves a crash.
- **Rule layering:** merged files may resolve different storages per file; the batch task supports per-element storage, but the fork's `watch` flush does not. Do not reuse the watch flush here.
- **Callback data size:** adding `MergeBatch` grows the serialized `tcbdata.Add`; verify the conflict/storage callbacks still fit Telegram's 64-byte limit with N files. If not, the existing flow already fails for large N; do not change the encoding in this plan.
- **Upstream bug, not merge damage:** `msgelem/storage.go` losing `MergeBatch` exists upstream too. Fix it in the fork and note it for the next upstream merge; do not "fix" it by changing the callback encoding.
- **Dedup scope:** merged batches can contain files from different chats; dedup is per (user, storage, file id), so cross-chat duplicates are intentionally skipped.

## Success Criteria

- Merge-forward ON/OFF behavior matches upstream docs and the fork's dedup/SkipLarge guarantees, including the storage-picker flow.
- `BuildAddSelectStorageKeyboard` preserves `MergeBatch`; the regression test exercises that hop.
- Watch code paths are untouched (no `MergeForward` read, no batch-shape change).
- API + web toggle persist; migration v3 supplies the column.
- All targeted tests pass.
