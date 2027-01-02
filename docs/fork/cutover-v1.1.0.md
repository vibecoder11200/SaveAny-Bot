# Production cutover: fork.3 (schema 3 → 5)

Copy → switch runbook. Every step runs against a copy first; production only
moves once the copy is green.

> **v0 source?** If the live database has no `schema_migrations` table (the
> pre-v1 fork schema), do **not** follow this runbook: use the v0 importer
> (`--fork-db`) in [migration-v0-to-v1.md](./migration-v0-to-v1.md). That path
> was used for the 2026-12-26 production cutover; it also requires a fresh data
> dir, a copy of the v0 DB, and a userbot re-login afterwards. The old data dir
> is never mutated, so rollback is a service restart pointing back at it.
> Rehearse this on a copy first.

## Which jump

| Live schema | Release | Ladder | Notes |
|---|---|---|---|
| 2 | `v1.1.0-fork.2` | 2 → 3 | `users.merge_forward`; historical, already done in production |
| 3 | `v1.1.0-fork.3` | 3 → 5 | 4 adds `task_records.owner_user_id`, 5 adds the Telegram ledger and move intents |

Both jumps write an automatic snapshot of the live database before the first
schema change: `saveany.db.pre-v<applied>`, mode `0600`, verified with
`PRAGMA integrity_check`. A snapshot that cannot be written or verified stops
the migration, so a failed upgrade always has a file to fall back on.

## 0. Preconditions

- New binary/image: `v1.1.0-fork.3` (schema 5) built with the UI embedded for
  the main image.
- Production data dir path (`DATA_DIR`), config path (`CONFIG`), and the exact
  service command (systemd unit, compose file or bare binary).
- Free disk for a full copy of `DATA_DIR` (DB + WAL/SHM + cache/temp + storage
  roots) plus the snapshot the migration itself writes.
- Web console reachable and a web token or admin password at hand.

## 1. Stop and back up

Stop the bot first; copying a live SQLite file (or only the `.db` without
`-wal`) can lose the last commits.

```bash
systemctl stop saveany-bot            # or: docker compose stop
sqlite3 "$DATA_DIR/saveany.db" "PRAGMA wal_checkpoint(TRUNCATE); PRAGMA integrity_check;"
cp -a "$DATA_DIR" "$DATA_DIR.pre-fork.3"
```

Record the pre-upgrade evidence:

```sql
SELECT COALESCE(MAX(version),0) FROM schema_migrations;        -- 3
SELECT COUNT(*) FROM pragma_table_info('task_records') WHERE name='owner_user_id'; -- 0
SELECT COUNT(*) FROM users;
SELECT COUNT(*) FROM watch_chats WHERE deleted_at IS NULL;
SELECT COUNT(*) FROM saved_file_dedups;
SELECT COUNT(*) FROM telegram_saved_files;
SELECT COUNT(*) FROM task_records;
PRAGMA integrity_check;                                        -- ok
```

Compare these numbers before any test tooling touches the copy — a smoke test
that seeds rows makes the counts meaningless as upgrade evidence.

## 2. Upgrade the copy

Copy the data dir, not the config; storage roots inside the data dir are
already included. Keep the config beside the old dir.

```bash
cp -a "$DATA_DIR.pre-fork.3" "$DATA_DIR.fork.3-new"
# keep absolute config paths valid: either reuse the same paths via a
# bind/rename at switch time, or edit the copy's config.toml
./saveany-bot --data-dir "$DATA_DIR.fork.3-new" --config "$CONFIG.new"
```

Watch the boot log for `Database initialized`, `Database snapshot written to …
pre-v3` and no migration error. The expected ladder is 3 → 5.

Post-upgrade evidence (same SQL as above): version 5, `owner_user_id` = 1,
counts unchanged, `integrity_check` = ok, and `saveany.db.pre-v3` present next
to the database.

```bash
curl -f -H "Authorization: Bearer $TOKEN" http://127.0.0.1:28080/api/v1/meta | jq -e '.schema_version==5'
```

## 3. Functional smoke on the copy

1. Web login (token and cookie), list users/watch/storages.
2. Save one file; save the same file again → dedup skip; `/history` shows it.
3. `POST /api/v1/uploads` a small file to local storage; confirm the task
   completes and the file lands; repeat with an existing name → `_1` rename.
4. Cancel an in-flight upload; no `web-upload/<task_id>` directory remains.
5. Toggle merge-forward on a test user; send two media inside the window;
   one batch with one new subdirectory.
6. Storage browser: list a local storage, stat a file, copy it, move it, delete
   it. Without an explicit `web.api_token` the destructive routes answer
   `403 not_configured`.
7. `/tasks` shows the owner column; a second whitelisted account cannot see or
   cancel the first account's tasks.
8. Restart once: queued/upload tasks resume or fail with a clear error; watch
   catch-up runs with cursors.
9. `/status` renders; `GET /api/v1/system/update` is reachable, and a version
   check with no release published answers cleanly.

The copy must be started with **blanked credentials** (`telegram.token` and the
userbot settings emptied): a copy that still holds the live token starts a
second poller (`409`) and duplicates the MTProto auth key
(`AUTH_KEY_DUPLICATED`).

## 4. Switch

Stop the service, point it at the upgraded copy (same absolute data-dir path),
start the new binary/image.

```bash
systemctl stop saveany-bot
mv "$DATA_DIR" "$DATA_DIR.pre-fork.3-live"
mv "$DATA_DIR.fork.3-new" "$DATA_DIR"
systemctl start saveany-bot
```

Docker equivalent: update the volume/bind source to the upgraded copy and the
image tag to `v1.1.0-fork.3`, then `docker compose up -d`.

Re-run the meta check with a failing assertion (`curl -f … | jq -e
'.schema_version==5'`), `/status`, a save + dedup repeat, one web upload and one
storage-browser operation against the switched instance.

## 5. Rollback

Schema 5 is irreversible for fork.2: the older binary refuses a
`schema_migrations` row above its own version, so the database must go back to
its pre-migration state.

```bash
systemctl stop saveany-bot
mv "$DATA_DIR" "$DATA_DIR.failed-fork.3"
cp -a "$DATA_DIR.pre-fork.3" "$DATA_DIR"          # full pre-upgrade dir
systemctl start saveany-bot                       # fork.2 image, schema 3
```

If only the database needs reverting inside an otherwise good data dir, restore
the automatic snapshot instead and delete the newer `-wal`/`-shm` files:

```bash
rm -f "$DATA_DIR/saveany.db-wal" "$DATA_DIR/saveany.db-shm"
cp -a "$DATA_DIR/saveany.db.pre-v3" "$DATA_DIR/saveany.db"
```

- Do not hand fork.2 the upgraded database: it answers a schema-too-new error
  and exits.
- Upstream handoff instead of fork rollback: `DELETE FROM schema_migrations
  WHERE version >= 4;` then boot stock upstream v1.1.0 (it supports 2, so also
  `DELETE FROM schema_migrations WHERE version = 3;`). Fork tables are ignored;
  booting the fork again repairs them via `EnsureForkSchema` and re-runs the
  remaining migrations.
- Keep `$DATA_DIR.pre-fork.3` and the previous image until the new instance has
  run clean for the agreed burn-in window.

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
- `/update` and `POST /api/v1/system/update` take the same snapshot before
  replacing the binary and refuse to update when it fails (`snapshot_failed`).
