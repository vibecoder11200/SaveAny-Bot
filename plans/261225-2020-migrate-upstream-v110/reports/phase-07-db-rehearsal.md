# Phase 7 — DB rehearsal transcript

Date: 2026-12-26. Environment: Windows 10, local copies under `D:/tmp/rehearsal`.
Binaries: pre-merge fork (`main` @ `67bec85`), merged fork (`migrate/upstream-v1.1.0`),
stock upstream v1.1.0 (`e9d5a93`). DB accessed with Python `sqlite3`; servers run via
`testenv` (local storage, seeded user 10001).

> The production data dir is on the user's server and was not available on this
> machine. The v2 database was therefore produced by the pre-merge fork binary
> itself (`testenv`), seeded with a watch, a dedup row and a rule, and then
> upgraded. The same steps must be repeated on a copy of the production DB
> before the production cutover.

## 1. Pre-upgrade (fork schema 2)

| Check | Value |
|-------|-------|
| `MAX(version)` | 2 |
| `users.merge_forward` | absent |
| users / watch_chats / saved_file_dedups / rules / storages | 1 / 1 / 1 / 1 / 1 |
| `PRAGMA integrity_check` | ok |
| `GET /api/v1/meta` | `schema_version: 2`, no `upload` task type |

Data dir copied (`data-old` → `data-new`) after `PRAGMA wal_checkpoint(TRUNCATE)`.

## 2. Upgrade copy (merged binary)

- Boot log: `Database initialized` (migration 2 → 3); `EnsureForkSchema` no-op.
- Post: `MAX(version)` = 3, `users.merge_forward` present, counts unchanged
  (task_records +1 from the upload smoke), `integrity_check` ok.
- `GET /api/v1/meta` = `schema_version: 3`; task types include `upload`.
- Web upload: `POST /api/v1/uploads?storage_id=1&path=smoke&filename=smoke.txt`
  → 201, task `completed`, path `smoke\smoke.txt`, file on disk.

### Config-path finding

The local storage `base_path` lives in the DB (`storages`), not `config.toml`;
pointing the upgraded copy at a *different* absolute path made uploads land in
the old data dir. This is why the runbook switches by renaming the copy into
the original path; the rehearsal repeated the upload after the rename and the
file landed in `data-old/downloads/smoke/smoke2.txt`.

## 3. Switch rehearsal

`data-old` → `data-old.pre-v1.1.0`, `data-new` → `data-old`, service restarted
against the same path: `schema 3`, upload completed, file present.

## 4. Rollback rehearsal

Stopped; `data-old` → `data-new.post`, `data-old.pre-v1.1.0` → `data-old`;
pre-merge binary booted: `GET /api/v1/meta` = `schema_version: 2`, user list
intact (id 1, chat 10001). No restore SQL needed because the old dir was never
upgraded.

## 5. Upstream v1.1.0 adoption

Stock upstream `testenv` produced: version 2, `merge_forward` present,
`saved_file_dedups`/`telegram_saved_files` absent, `media_filter` absent,
watch_chats without fork columns.

Merged binary boot: `WARN Database is missing fork schema objects; repairing`,
then `Database initialized`. Post-check: version 3, both fork tables, `media_filter`,
all four watch columns, all three partial indexes. `GET /api/v1/meta` = 3;
upload task completed.

## 6. Handoff return

Copy of the upgraded DB with `DELETE FROM schema_migrations WHERE version = 3`
and the two fork tables dropped:

- Stock upstream v1.1.0 boots: `GET /api/v1/meta` = `schema_version: 2`, no errors.
- Merged fork boots again: `WARN Database is missing fork schema objects; repairing`,
  version 3, both tables and all three indexes recreated, users preserved.

## 7. Outstanding

- Run the identical upgrade on a copy of the **production** DB (counts,
  `integrity_check`, cursors) before the production cutover. The runbook in
  `docs/fork/cutover-v1.1.0.md` and the migration guide reflect exactly the
  rehearsed steps.
