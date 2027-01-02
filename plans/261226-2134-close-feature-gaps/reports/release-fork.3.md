---
title: "Release report: v1.1.0-fork.3 pre-tag verification"
status: awaiting-tag-approval
date: 2027-01-02
host: "160.30.113.48 (AnVPS, Ubuntu 24.04, 2 vCPU, 3 GB RAM, 35 GB disk)"
real-tree: "main @ 9045d63"
---

# Release report: `v1.1.0-fork.3`

Pre-tag verification ran on the production host and locally. Production itself
was not modified: the live container `saveany-bot-v1` still runs
`ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.2` (up 7 days) with its database
at schema 3. Nothing is pushed or tagged.

## Environment facts that shaped the run

- The live service does **not** use `/opt/saveany-bot/docker-compose.yml`. The
  running container comes from `/opt/saveany-bot.v1-new/docker-compose.yml`
  (project dir `/opt/saveany-bot.v1-new`, `network_mode: host`,
  `entrypoint: ["/app/saveany-bot"]`, and
  `command: ["--data-dir","/app/data","--config","/app/config.toml","--fork-db","/srv/v0.db"]`).
  The data dir is `/opt/saveany-bot.v1-new/data`, so the December cutover moved
  it; the old `/opt/saveany-bot/data/saveany.db` is the untouched v0 file.
- The host has 1.3-1.5 GB free of 35 GB (96-97% full, 35 images across ~38
  containers) and no Go toolchain, so the Go matrix cannot run there without
  endangering other tenants. The rehearsal used a 1 MB SQLite copy plus a
  cross-built static binary in `/tmp`; the image builds ran locally.
- The live database runs with a 2.8 MB WAL, so the rehearsal copy was taken with
  SQLite's online backup API instead of stopping production. No downtime was
  needed and none was taken.
- Live pre-upgrade state: schema 3, users 5, watch_chats 3, saved_file_dedups
  2366, telegram_saved_files 2786, task_records 12, storages 6 (1 Alist, 5
  Telegram, no local storage).

## Matrix

| Check | Where | Result |
|---|---|---|
| `go build ./...` | Windows | pass |
| `go build -tags=no_jsparser ./...` | Windows | pass |
| `go build -tags=no_jsparser,no_playwright ./...` | Windows | pass |
| `go vet ./...` and `go vet` with those tags | Windows | pass |
| `go test -count=1 ./...` | Windows | pass, zero failing packages |
| `go test -count=1 -tags=sqlite_glebarez ./...` | Windows | pass, zero failing packages |
| `go test -race ./core/... ./pkg/queue/... ./storage/...` | Linux container | pass (two full runs, all packages ok) |
| `go test -race -count=5 ./core/` (stress) | Linux container | pass, 5 iterations |
| `vue-tsc --noEmit` | Windows | pass |
| `hugo --minify --panicOnWarning` (0.147.0 extended) | Linux container | pass, 49 pages, both locales |
| `bash scripts/check-docs-coverage.sh` | Windows | `docs coverage: OK` |
| `go test ./api -run TestDocumentedErrorCodes` | Windows | pass |

One flake, recorded rather than hidden: the first cold `-race` run failed in
`./core` with `UNIQUE constraint failed: task_items.task_id, task_items.index`
while finishing a task record, plus an "interrupted; it will resume after
restart" line. It did not reproduce in two subsequent full-set runs, a run of
`./core` alone, or five consecutive `-count=5` runs under `-race`. No code was
changed; the failure is timing-sensitive and worth a follow-up issue, not a
release blocker on this evidence.

Not run: `-tags=e2e` suites (no dedicated Telegram credentials; running them
against production data would start a second poller, which is exactly what the
credential-blanked copy avoids), Playwright UI e2e (needs a running console
with a browser), and multi-arch image builds (CI publishes those on tag).

## Upgrade rehearsal (3 -> 5)

Copy prepared with `sqlite3` online backup, then edited in place: `telegram.token`
blanked (it was present), userbot disabled and its session/phone cleared,
`temp.base_path` redirected to `/tmp`, `web.api_token` set to a rehearsal-only
value, and one `rehearsal-local` storage added so the file routes had a target.
No session files were copied.

Pre-migration evidence from the copy: schema 3, integrity `ok`, counts
5 / 3 / 2366 / 2786 / 12, storages 6.

Ran `saveany-bot version` -> `1.1.0-fork.3 linux/amd64, Commit: e494a09`, then
the binary against the copy:

```
20:34:19 INFO Database snapshot written to /tmp/sab-rehearsal/data/saveany.db.pre-v3
20:34:19 INFO Database initialized
20:34:19 INFO successfully loaded 7 storages
20:34:19 INFO Web UI available at http://127.0.0.1:28081/
```

Post-migration evidence: `GET /api/v1/meta` -> `{"api_version":"v1","schema_version":5}`
with a failing-style assertion, schema 5, `task_records.owner_user_id` present,
counts unchanged 5 / 3 / 2366 / 2786 / 12, storages 7, integrity `ok`, snapshot
`saveany.db.pre-v3` (1,081,344 bytes, mode 0600) next to the database, and the
new tables `telegram_media_groups`, `telegram_media_group_items`,
`file_move_intents`.

Functional smoke against `rehearsal-local` (storage id 7, capabilities
`stat/delete/copy/move/list/read` true, `recursive_delete` false):

- Unauthenticated `/api/v1/meta` -> 401.
- `POST /api/v1/uploads` -> 201, task `dcsfq959namnm9946fi0` completed, file
  listed with size 18 and `can_delete/can_copy/can_move` true.
- `stat` -> path, size 18, `can_delete` true.
- `copy op.txt -> op2.txt` -> `{storage_id:7, source_path:"op.txt", target_path:"op2.txt"}`;
  `move op2.txt -> op3.txt` -> target `op3.txt`; listing `["op.txt","op3.txt"]`.
- Copy onto an existing name without overwrite -> 409; with `overwrite:true` -> 200.
- `DELETE` on the storage root -> 400 (directory delete refused).
- `DELETE` of both files -> 200, listing empty, downloads dir empty.

Not exercised in the rehearsal, by design: the bot save path, dedup skip and
`/history`, because the copy has no credentials. Those are verified at the
production gate with the real bot running.

## Crash-loop drill

1. `fork.2` (commit `eb61072`) against the migrated file exits 1:
   `Database migration failed: database schema version 5 is newer than supported version 3`.
   This is why rollback must restore the file, not just the image.
2. Forced post-migration start failure: `fork.3` with `--listen 127.0.0.1:8080`
   while production holds the port exits 1:
   `Init failed error="failed to listen on 127.0.0.1:8080: ... address already in use"`.
3. Recovery: restored `saveany.db.pre-v3` over `saveany.db` (after removing
   `-wal`/`-shm`). `fork.2` boots, `/api/v1/meta` -> `schema_version:3`, counts
   5 / 3 / 2366 / 2786 / 12, integrity `ok`, `Database initialized` logged.

Recovery command, as rehearsed:

```bash
docker stop saveany-bot-v1
mv "$DATA_DIR" "$DATA_DIR.failed-fork.3"
cp -a "$DATA_DIR.pre-fork.3" "$DATA_DIR"     # full pre-upgrade dir
# or, database only:
rm -f "$DATA_DIR/saveany.db-wal" "$DATA_DIR/saveany.db-shm"
cp -a "$DATA_DIR/saveany.db.pre-v3" "$DATA_DIR/saveany.db"
docker start saveany-bot-v1                   # previous image, schema 3
```

## Images

Built locally from `9045d63` with the same Dockerfiles CI uses:

| Image | Tag | Id | Size |
|---|---|---|---|
| main (UI + ffmpeg + yt-dlp) | `sab:fork3-main` | `5e039d0ce161` | 604 MB |
| micro (alpine, no UI/tooling) | `sab:fork3-micro` | `4991f97070c3` | 116 MB |
| pico (scratch, glebarez) | `sab:fork3-pico` | `594a4c161dc7` | 86.4 MB |

Smokes, each on a seeded `testenv` instance:

- main: UI index 200 (`<title>SaveAny-Bot`), `/api/v1/meta` -> api v1 schema 5,
  `ffmpeg version 9.1`, `yt-dlp 2026.12.12`.
- micro: schema 5, `POST /api/v1/uploads` -> 201, task `completed`,
  `smoke.txt` listed, capabilities `stat/delete/copy/move/list/read`.
- pico: same results as micro (scratch image, glebarez driver, no shell).

Registry digests are produced by CI on tag; these are local build ids.

## Findings

- **Fixed during this run:** `installation.md` used `tabs`/`tab` shortcodes that
  neither the site nor the Hugo Book theme defines, so any Hugo build failed on
  that page. Replaced with headings in both locales; the site builds clean.
  Committed as `docs: replace the tabs shortcodes the theme never provided`.
- The plan's production check read the API token from `/run/sab-token`, which
  does not exist in this container. The token is printed once at boot; the
  checklist and phase file now read it from `docker logs saveany-bot-v1`.
- Production has `web.api_token` empty and `web.owner_chat_id` unset. The
  destructive storage routes therefore answer `403 not_configured` until an
  operator sets a token, and the owner falls back to the first whitelisted user.
  Both are configuration decisions for the production gate, not defects.
- The image entrypoint under `/opt/saveany-bot.v1-new` overrides
  `entrypoint: ["/app/saveany-bot"]`, so the argument-dropping default
  entrypoint does not affect production.

## Residual risks

- Telegram copy/move are copy-then-delete; a failed delete leaves both copies
  and is reported.
- Telegram albums are capped at 10 items per media group; a split upload is
  recorded as one unmapped path and refuses delete/copy/move.
- Parser plugins are trusted code; the egress policy is a mitigation.
- S3 has no list/read, so it cannot be a transfer source or browsed.
- The `core` race flake above.

## Pending gates

1. Tag approval: push `main`, tag `v1.1.0-fork.3`, watch `Build Release` and
   `Build Docker` to green, confirm a non-prerelease `latest` and that
   `/api/v1/system/update` sees it.
2. Production approval: switch `saveany-bot-v1` to the published image, verify
   with failing checks, record the final section here.
