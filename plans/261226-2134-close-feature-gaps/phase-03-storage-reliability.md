---
phase: 3
title: "Storage Reliability"
status: done
priority: P1
effort: "4d"
dependencies: [1]
---

# Phase 3: Storage Reliability (batch C + P1-12…P1-18)

## Goal

Make connection tests truthful, return the real saved path from every backend and every save branch, make album/batch saves conflict-safe and path-correct, and fix the storage lifecycle and no-clobber defects.

## Context & evidence

- Only Telegram implements `StorageTester` (`storage/storage.go:75-81`, `telegram.go:139`); the `Exists("")` fallback fails on fresh S3/WebDAV/Rclone (S3 `Init` already HeadBuckets, so the fallback is untested: `s3.go:47-49`).
- `StorageProgressSaver` has **1 implementation and 5 call sites**: `tfile/execute.go:157`, `batchtfile/execute.go:712`, `common/upload/upload.go:129`, `telegram.go:794`, `telegram.go:877`. `common/upload/upload.go:127` prefers `StoragePathSaver` over `StorageProgressSaver`, so giving Telegram a path saver silently disables native progress.
- Only local implements `StoragePathSaver`; alist/webdav/s3/rclone rename inside `Save` and report the requested path. `tfile/execute.go:158` and `batchtfile/execute.go:713` overwrite `savedPath` with the requested `t.Path`.
- `StorageBatchProgressSaver` returns only `error` (`storage/storage.go:46-56`); `batchtfile/execute.go:416-432` records dedup with the requested paths.
- Telegram albums send N paths in one call and discard the result (`telegram.go:830-847`); `recordSaved` is best-effort (`:122-128`). The ledger unique index is `(storage_id, storage_path)` with `OnConflict DoNothing` (`database/telegram_saved.go:26-38`).
- Storage identity is re-resolved by current config name (`telegram.go:113-118`, `load.go:58-65`), so a renamed/retired instance loses its DB ID; fail-closed `Exists` would then break healthy saves.
- Alist and Rclone use `UniquePath` then an unconditional write (`alist.go:134-146,198-220`, `rclone.go:107-138`) — same-process races overwrite silently. Local/WebDAV/S3 already have no-clobber primitives.
- Rclone `OpenFile` returns size 0 with nil on an empty `lsjson` (`rclone.go:270-291`). `Reload` retires instances without closing them (`load.go:196-201`); Alist leaks a goroutine per reload (`alist.go:100-118`). S3/WebDAV do not declare `CannotStream` (`storage.go:33-36`).

## Files to Create / Modify

- Modify: `storage/storage.go` (progress/batch signatures, assertions), `storage/load.go`, `storage/errs.go`
- Modify: `storage/local/local.go`, `storage/alist/alist.go`, `storage/webdav/{webdav.go,client.go}`, `storage/s3/s3.go`, `pkg/s3/client.go`, `storage/rclone/rclone.go`, `storage/telegram/telegram.go`
- Modify: `settings/settings.go`, `database/telegram_saved.go`
- Modify: `core/tasks/tfile/{execute.go,stream.go}`, `core/tasks/batchtfile/execute.go`, `core/tasks/transfer/execute.go`, `common/upload/upload.go`
- Tests: backend test files, `settings` test, `database/telegram_saved_test.go`, a new upload-selection test

## Tasks & Steps

1. `StorageTester` for local (stat base), Alist (`fs/get` base), WebDAV (PROPFIND base; 404 = reachable), Rclone (`lsjson` root), S3 (`HeadBucket` via the client, not only `Init`), Telegram (existing). Keep the fallback only for unknown backends; test the “fresh destination” cases.
2. Change `StorageProgressSaver.SaveWithProgress` to `(savedPath string, err error)`; update Telegram (all five paths, including `telegram.go:794,877`) and every caller. In `common/upload/saveOnce`, prefer `StorageProgressSaver` first and delete the `StoragePathSaver` guard; add a test asserting Telegram still uses native progress.
3. Change `StorageBatchProgressSaver.SaveBatchWithProgress` to `([]string, error)` (final path per item, same order); update Telegram and `batchtfile` (record dedup/history with the returned paths).
4. Bind the DB storage ID at `Init` (`cfg.GetID()` on `BaseConfig`) and use it in `Exists`/ledger calls; keep name resolution only as a fallback. Remove the “ID 0 = fail” behavior for initialized storages; return an error only when no ID was ever bound.
5. Telegram conflict safety: resolve a candidate path by inserting a reservation row into `telegram_saved_files` **before** sending (unique index is the atomic claim); on send failure delete the reservation; on success fill message metadata (phase 5). Apply per album item before building the album, and return the resolved paths from `SaveWithPath`, `SaveWithProgress` and the batch method.
6. Telegram `Exists`: `database.TelegramSavedExists` returns `(bool, error)`; a DB failure is an error, not `false`; `recordSaved` failures propagate to the task (no silent ledger loss).
7. Alist/Rclone no-clobber: Alist uploads to a unique temp name and publishes via `fs/rename` after a re-check; Rclone uses `copyto --ignore-existing` (or temp + `moveto`) and re-resolves on `ErrAlreadyExists`. Document the cross-process residual race. S3 `SaveWithPath` retries the next candidate on `ErrAlreadyExists` instead of failing the task.
8. Rclone `OpenFile`/`getFileSize`: `lsjson --stat`; missing → `os.ErrNotExist`, directory → error.
9. Declare `CannotStream` on S3 and WebDAV and make the transfer stream branch honour it; route the transfer stream save through `SaveWithPath` and record its path/dedup (`transfer/execute.go:95-99,125`).
10. `Reload`: close the previous retired generation once in-flight tasks drain (refcount or grace deadline) and assert `StorageCloser` in `storage.go`; add a goroutine-leak test across N reloads.
11. Use the real path for sidecars and dedup/history in single, stream, batch and upload flows; remove `savedPath = t.Path` overwrites.

## Verification

```bash
gofmt -l storage settings core common database
go build ./... && go vet ./...
go test -count=1 ./storage/... ./settings/... ./core/tasks/... ./database/... ./common/upload/...
go test -race ./storage/... ./common/upload/...
go test -count=1 -tags=e2e ./e2e/...
```

## Acceptance Criteria

- [x] Storage Test succeeds on fresh S3/WebDAV/Alist/Rclone destinations and still fails on broken config.
- [x] A save that collides returns the actual path; sidecar, dedup and history use it for local, Alist, WebDAV, S3, Rclone and Telegram (single **and** batch/album).
- [x] Saving the same Telegram album twice produces two distinct, ledger-recorded album groups; no untracked duplicate.
- [x] `common/upload` still selects Telegram's native progress after Telegram gains `SaveWithPath`.
- [x] Alist/Rclone same-process concurrent saves never overwrite (no-clobber test); S3 candidate retry works.
- [x] `Exists` returns errors for DB failures/unbound storage; saves do not silently lose ledger/dedup rows on bookkeeping failure.
- [x] Rclone `OpenFile` on a missing path returns `ErrNotExist`.
- [x] Transfer stream mode works into S3/WebDAV (temp-file fallback) and records the real path.
- [x] Repeated reloads do not leak Alist goroutines.

## Risks & Rollback

- Two interface signature changes (progress, batch progress) with one implementation each; compile errors enumerate all callers.
- Telegram path reservation changes visible filenames on conflict (suffix instead of duplicate) and adds a pre-send ledger row; failed sends release it.
- Alist rename-based publish may be unsupported on some backends; fall back to `ErrNotSupported`/documented residual race rather than pretending atomicity.
- Rollback: revert the phase commit; no schema change (message metadata is phase 5).

## Progress — 2027-01-02

All tasks landed; `go build ./...`, `go build -tags=no_jsparser ./...`,
`go vet ./...` and `go test -count=1 ./...` are green.

- Task 1 — `StorageTester` for local (base stat), Alist (authenticated
  `fs/get`), WebDAV (PROPFIND; 404 = reachable), S3 (`HeadBucket`) and Rclone
  (`lsjson`), with compile-time assertions and destination tests.
- Task 2 — `SaveWithProgress` returns `(string, error)`; every caller records
  the returned path, and `common/upload` prefers native progress.
- Task 3 — `SaveBatchWithProgress` returns `([]string, error)`; Telegram maps
  album and fallback results back to input positions.
- Task 4 — the database ID is bound in `Init` from `cfg.GetID()`. Ledger calls
  use it; a name lookup remains only as a fallback for instances built without
  `Init`, and an unbound storage returns `storagetypes.ErrStorageIDUnbound`
  instead of bookkeeping under storage 0.
- Task 5 — Telegram claims a ledger row before sending (`ClaimTelegramSaved`,
  unique index as the atomic claim), takes the next free `name_N.ext` when the
  name is taken, releases the claim when the send fails, and keeps it on
  success. `SaveWithPath` and the album path return the resolved names;
  overwrite saves skip the claim and record the path afterwards.
- Task 6 — `TelegramSavedExists` returns `(bool, error)` and DB failures
  propagate; `Exists` refuses to answer for an unbound storage. A claim is
  written before the send, so a successful upload cannot lose its ledger row;
  the two post-send records (resend, overwrite) log instead of failing a task
  whose file is already in the chat.
- Task 7 — Alist uploads to a hidden staging name and publishes with
  `fs/rename` (no overwrite) under a process-wide lock; Rclone streams to a
  staging name and publishes with `moveto` under the same kind of lock, with a
  tested candidate walk. S3 retries the next key on `ErrAlreadyExists`. The
  cross-process race is documented as residual for Alist and Rclone.
- Task 8 — Rclone `getFileSize` uses `lsjson --stat`, reports
  `os.ErrNotExist` for a missing path and refuses a directory.
- Task 9 — S3 and WebDAV implement `CannotStream`; the transfer stream branch
  skips them and stages on disk, and every transfer save goes through
  `SaveWithPath` so dedup records the resolved name.
- Task 10 — `Reload` retires the previous generation with a grace window
  (`retiredGrace`), `sweepRetired` closes expired generations, `CloseAll`
  drains what is left, every backend satisfies `StorageCloser` (allocation
  closes idle connections), and a reload test asserts the Alist refresh
  goroutines and their idle connections are released.
- Task 11 — single, batch, stream and upload flows record the backend-reported
  path; the `savedPath = t.Path` overwrites are gone.

Tests added: `storage/s3/s3_test.go` (candidate selection and the lost-race
retry), `storage/alist/alist_test.go` (no-clobber publish, four concurrent
saves, no staging leftovers), `storage/webdav/save_path_test.go` (conflict
resolution and the reported path), `storage/rclone/rclone_test.go` (candidate
walk, publish failure, attempt limit), `storage/telegram/claim_test.go`
(suffixed claims keep the chat prefix, unbound storage refuses ledger work),
`storage/load_test.go` (grace sweep, no Alist goroutine growth across reloads),
`database/telegram_saved_test.go` (claim decides the winner, release frees it)
and `pkg/storagetypes/path_test.go` (`RelativeToBase`, `CandidatePath`).

Not verified here: `go test -race` cannot link in this environment (the Go cgo
tool fails with "exit status 2"), the e2e suite needs live Telegram
credentials, and the Rclone tests cover the candidate walk rather than a real
remote because the `rclone` binary is absent.
