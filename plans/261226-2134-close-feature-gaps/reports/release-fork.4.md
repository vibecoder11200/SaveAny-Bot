---
title: "Release report: v1.1.0-fork.4"
status: deployed to production
date: 2027-01-03
host: "160.30.113.48 (AnVPS), compose at /opt/saveany-bot.v1-new"
real-tree: "main @ fd9cc31, released tag v1.1.0-fork.4"
---

# Release report: `v1.1.0-fork.4`

Bug-fix batch over fork.3: skips are now reported as skips instead of completed
saves. No schema change (still 5), so the data directory stays compatible with
either image and a rollback needs no database restore.

## What shipped

| Finding | Change |
|---|---|
| Duplicate save showed `✅ Completed` | The single-file done message renders `single_skipped_duplicate` / `single_skipped_large` and names the path that already holds the file. |
| Batch summary lost execution-time skips | Skipped items (`ItemPhaseSkipped`) are counted in the running summary and the final markup, added to creation-time skips. |
| Six task types stored a skip as `completed` | `core.SkipReporter` is implemented by aria2dl, directlinks, parsed, telegraph and ytdlp; transfer marks skipped items in `ItemResults`. |
| Watch catch-up skipped a chat silently | The boot run collects chats with no cached peer and sends one notice per owner naming them and the fix (`/watch` → Sync peers, restart). |
| Task status hid skips | `taskstatus.Skipped` is terminal and derived in lifecycle; task events, `GET /api/v1/meta` and the console carry it. |

## Release artifacts

- Tag `v1.1.0-fork.4` at `fd9cc3177cfcc958ffb22b8673738b1c0abf0c9a`.
- Docker publish run 53333493753 (main, micro, pico; amd64 + arm64) and Build
  Release run 53333493733 both succeeded; `latest`, `1.1.0`, `1.1.0-fork.4` and
  `sha-fd9cc31` all point at this tag.
- Image digest `sha256:e30490d725f30347e5b4ef0179a4c61161750f89515e3c5831b915f47114d968`.

## Pre-flight

1. `backups/data-snapshot-fork3-20270103-004140.tgz` — `saveany.db` plus its
   `-wal`/`-shm` taken with the bot stopped, 03:41 local (20:41 UTC previous
   day); this tarball is the authoritative rollback point.
2. `backups/saveany.db.fork3-20270103-004126` — convenience copy of the main
   file only. Not authoritative on its own: it was copied while the WAL was
   live.
3. `docker-compose.yml.fork3.bak` beside the live compose file.

## Switch

All times UTC, 2027-01-02.

1. `image:` retagged `1.1.0-fork.3` → `1.1.0-fork.4` in
   `/opt/saveany-bot.v1-new/docker-compose.yml`.
2. `docker compose pull` completed (no DNS trouble this time), then
   `docker compose up -d` recreated `saveany-bot-v1` at 17:48.

## Verification

| Check | Result |
|---|---|
| Container | `saveany-bot-v1` up on `ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.4` |
| `GET /health` | `{"status":"ok","version":"1.1.0-fork.4"}` |
| `GET /api/v1/meta` | `schema_version: 5`; `task_statuses` now includes `skipped` |
| Boot log | Database initialized, 6 storages loaded, web server on 8080, bot and userbot logged in |
| Watch catch-up | Ran for 3 watches; warned for chats `-1002688384341` and `-1003721580328` (no cached peer) and sent the new notice (no send error logged) |
| Old task rows | Still read `completed`; statuses are written at run time, so only runs after this switch can record `skipped` |

## Rollback

Retag the compose `image:` back to `1.1.0-fork.3` (or restore
`docker-compose.yml.fork3.bak`) and `docker compose up -d`. The schema did not
change, so the data directory needs no restore; use the snapshot tarball only if
the database itself is damaged.

## Open items

1. Manual smoke still needed: send a file the account already saved. Expect
   `⏭️ Duplicate skipped` in the notification and `skipped` on the task, not
   `✅ Completed`.
2. Chats `-1002688384341` and `-1003721580328` still have no cached peer. Run
   `/watch` → Sync peers, then restart; the next boot backfills them and the new
   notice should stop appearing.
3. The Alist storage `Drive Hub Hehe` (id 1) still points at base path `/3X`,
   which does not exist; unrelated to this release.
