# Production cutover: v1.1.0-fork.1+ (schema 3)

Copy → switch runbook.

> **v0 source?** If the live database has no `schema_migrations` table (the
> pre-v1 fork schema), do **not** follow this 2→3 runbook: use the v0 importer
> (`--fork-db`) in [migration-v0-to-v1.md](./migration-v0-to-v1.md). That path
> was used for the 2026-12-26 production cutover; it also requires a fresh data
> dir, a copy of the v0 DB, and a userbot re-login afterwards. The old data dir is never mutated, so rollback is a
service restart pointing back at it. Rehearse this on a copy first
(`docs/fork/migration-v0-to-v1.md`).

## 0. Preconditions

- New binary/image: `v1.1.0-fork.1` (schema 3) built with the UI embedded for
  the main image.
- Production data dir path (`DATA_DIR`), config path (`CONFIG`), and the exact
  service command (systemd unit, compose file or bare binary).
- Free disk for a full copy of `DATA_DIR` (DB + WAL/SHM + cache/temp + storage
  roots).
- Web console reachable and a web token or admin password at hand.

## 1. Stop and back up

Stop the bot first; copying a live SQLite file (or only the `.db` without
`-wal`) can lose the last commits.

```bash
systemctl stop saveany-bot            # or: docker compose stop
sqlite3 "$DATA_DIR/saveany.db" "PRAGMA wal_checkpoint(TRUNCATE); PRAGMA integrity_check;"
cp -a "$DATA_DIR" "$DATA_DIR.v1.1.0-old"
```

Record the pre-upgrade evidence:

```sql
SELECT COALESCE(MAX(version),0) FROM schema_migrations;        -- 2
SELECT COUNT(*) FROM pragma_table_info('users') WHERE name='merge_forward'; -- 0
SELECT COUNT(*) FROM users;
SELECT COUNT(*) FROM watch_chats WHERE deleted_at IS NULL;
SELECT COUNT(*) FROM saved_file_dedups;
SELECT COUNT(*) FROM telegram_saved_files;
SELECT COUNT(*) FROM task_records;
PRAGMA integrity_check;                                        -- ok
```

## 2. Upgrade the copy

Copy the data dir, not the config; storage roots inside the data dir are
already included. Keep the config beside the old dir.

```bash
cp -a "$DATA_DIR.v1.1.0-old" "$DATA_DIR.v1.1.0-new"
# keep absolute config paths valid: either reuse the same paths via a
# bind/rename at switch time, or edit the copy's config.toml
./saveany-bot --data-dir "$DATA_DIR.v1.1.0-new" --config "$CONFIG.new"
```

Watch the boot log for `Database initialized` and no migration error. The
expected ladder is 2 → 3 (`users.merge_forward`).

Post-upgrade evidence (same SQL as above): version 3, `merge_forward` = 1,
counts unchanged, `integrity_check` = ok.

```bash
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:28080/api/v1/meta
# {"api_version":"v1", ..., "schema_version":3, ...}
```

## 3. Functional smoke on the copy

1. Web login (token and cookie), list users/watch/storages.
2. Save one file; save the same file again → dedup skip; `/history` shows it.
3. `POST /api/v1/uploads` a small file to local storage; confirm the task
   completes and the file lands; repeat with an existing name → `_1` rename.
4. Cancel an in-flight upload; no `web-upload/<task_id>` directory remains.
5. Toggle merge-forward on a test user; send two media inside the window;
   one batch with one new subdirectory.
6. Restart once: queued/upload tasks resume or fail with a clear error; watch
   catch-up runs with cursors.
7. `/status` renders; `GET /api/v1/system/update` is reachable.

## 4. Switch

Stop the service, point it at the upgraded copy (same absolute data-dir path),
start the new binary/image.

```bash
systemctl stop saveany-bot
mv "$DATA_DIR" "$DATA_DIR.pre-v1.1.0"
mv "$DATA_DIR.v1.1.0-new" "$DATA_DIR"
systemctl start saveany-bot
```

Docker equivalent: update the volume/bind source to the upgraded copy, then
`docker compose up -d`.

Re-run the meta check (`GET /api/v1/meta` reports the release's schema version
— 3 for this cutover, 5 on the current fork), `/status`, a save + dedup repeat
and one web upload against the switched instance.

## 5. Rollback

```bash
systemctl stop saveany-bot
mv "$DATA_DIR" "$DATA_DIR.failed-upgrade"
mv "$DATA_DIR.pre-v1.1.0" "$DATA_DIR"
# old binary/image (schema 2)
systemctl start saveany-bot
```

- The old binary refuses a schema-3 row: restore the dir, do not hand it the
  upgraded copy.
- Upstream handoff instead of fork rollback:
  `DELETE FROM schema_migrations WHERE version = 3;` then boot stock upstream
  v1.1.0 (it supports 2). Fork tables are ignored; booting the fork again
  repairs them via `EnsureForkSchema`.
- Keep `$DATA_DIR.pre-v1.1.0` until the new instance has run clean for the
  agreed burn-in window.

## Notes

- `web.max_upload_size_mb` defaults to **4096**; keep it unless the staging
  disk is small. Sysctl/proxy body limits (nginx `client_max_body_size`) must
  allow the same value.
- The web console is embedded in the main binary/image. micro/pico serve the
  API only; uploads work with a writable `temp.base_path`.
- Watch cursors (`last_message_id`) are untouched by the upgrade; compare them
  before/after.
- Config paths are often absolute: a copied data dir alone is not the
  instance. Diff the config and rehearse the exact commands.
