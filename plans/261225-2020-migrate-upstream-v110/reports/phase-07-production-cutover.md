# Phase 7 — production cutover transcript

Date: 2026-12-26 (host 160.30.113.48, `AnVPS`, Ubuntu 24.04).
Operator session over SSH (`root`, key `~/.ssh/anvps-megahost`).

## Reality check vs the plan

The plan assumed the production DB was a v1 fork at schema 2. It was not: the
live image was `saveany-bot:0.68.3-fork`, the DB at
`/opt/saveany-bot/data/saveany.db` had **no `schema_migrations`** and the v0
schema (`users.default_storage`, `dirs.storage_name`, `watch_chats.filter`,
`pending_tasks`, dedup ledgers keyed by storage name). The correct path was the
v0 importer (`--fork-db`), not only the 2→3 migration. The synthetic schema-2
rehearsal in [phase-07-db-rehearsal.md](./phase-07-db-rehearsal.md) remains valid
for v1-schema installs; this transcript is the real cutover.

## Pre-cutover evidence (v0, after clean stop + WAL checkpoint)

| Check | Value |
|-------|-------|
| `PRAGMA integrity_check` | ok |
| users / dirs / rules / watch_chats | 5 / 0 / 0 / 3 |
| saved_file_dedups / telegram_saved_files | 2314 / 2735 |
| pending_tasks | 0 (clean queue) |
| old image | `saveany-bot:0.68.3-fork`, container `saveany-bot` |

Backups (old dir never modified):

- `/opt/saveany-bot.v0-backup-20261226-093852` (23 MB, full data+config)
- `/opt/saveany-bot` left as the stopped old instance (data dir untouched)

## Copy → upgrade → switch

1. Old container stopped; v0 DB checkpointed and copied to
   `/opt/saveany-bot.v1-new/v0-snapshot.db`; old container restarted during the
   rehearsal, then stopped for the switch.
2. New dir `/opt/saveany-bot.v1-new` with a fresh `data/`, a new `cache/`, the
   old `config.toml` (read-only bind) and the **old `downloads/` shared**
   (`/opt/saveany-bot/downloads:/app/downloads`) so existing saved files stay
   visible to the v1 dedup ledger.
3. Rehearsal on the copy (blank Telegram token to avoid a second poller):
   import `users_created=0 watches=3 dedup_rows=2314 tg_saved_rows=2735
   storage_name_skips=0`, schema 3, 6 storages, web upload to a temporary local
   storage completed. Rehearsal container removed; upgraded copy kept.
4. Switch: fresh `data/` again, real `config.toml`, same image, container
   `saveany-bot-v1` (`docker compose` in `/opt/saveany-bot.v1-new`):
   entrypoint `/app/saveany-bot`, flags
   `--data-dir /app/data --config /app/config.toml --fork-db /srv/v0.db`.
   Old container stopped (kept, `Exited (143)`).

## Post-switch verification (live)

| Check | Value |
|-------|-------|
| `/health` | `{"status":"ok","version":"1.1.0-fork.2"}` |
| `/api/v1/meta` | version 1.1.0-fork.2, schema 3 |
| users / storages | 5 / 6 |
| users / watch / dedup / tg_saved | 5 / 3 / 2314 / 2735 |
| `PRAGMA integrity_check` | ok |
| Bot | `Bot initialization completed` (imported token) |

Import log (`saveany-bot-v1`):
`users_created=0 users_skipped_deleted=0 dirs=0 rules=0 watches=3
watch_fields_cleared=0 dedup_rows=2314 dedup_skipped=0 tg_saved_rows=2735
tg_saved_skipped=0 storage_name_skips=0`.

## Expected manual steps (v0 → v1)

1. **Userbot session is not portable** (`session is unauthorized`): log in the
   userbot in the web console (Telegram userbot). Watch catch-up needs it.
2. After the userbot login, restart the container once so the boot catch-up
   runs (it executes once per process start):
   `docker restart saveany-bot-v1`.
3. Web console: the app listens on `:8080`; ufw only exposes 22, so use an SSH
   tunnel (`ssh -L 8080:127.0.0.1:8080 root@160.30.113.48`) and open
   `http://127.0.0.1:8080/`. The generated admin password and the tokenized URL
   are in `docker logs saveany-bot-v1`; change the password after login.
4. Confirm a test save and a repeat save (dedup hit), plus `/history stats`.

## Rollback

```bash
docker stop saveany-bot-v1
docker start saveany-bot          # old v0 image, old data dir, untouched
```

The v0 backup dir and the old container remain in place. The new DB's schema is
3; the v0 binary ignores the new dir because it is not started.

## Images

`ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.2` (also `1.1`, `latest`,
`sha-eb61072`), release `v1.1.0-fork.2` non-prerelease with 10 assets.
