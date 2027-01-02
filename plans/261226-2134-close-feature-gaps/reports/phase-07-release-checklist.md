---
title: "Phase 7 release checklist (fork.3)"
status: awaiting-approval
created: 2027-01-02
---

# Phase 7 release checklist: `v1.1.0-fork.3`

Phases 1 to 6 are done and committed; `docs: publish every command and route
with a coverage guard` is the last of the seven shipping commits. Nothing is
pushed, tagged or deployed. This checklist is the handover for the two approval
gates in `phase-07-release-and-rollout.md`: it records what is already verified
locally, then the steps that need a go-ahead.

## What is already green (local tree, 2027-01-02)

| Check | Result |
|---|---|
| `go build ./...` | pass |
| `go build -tags=no_jsparser ./...` | pass |
| `go build -tags=no_jsparser,no_playwright ./...` | pass |
| `go vet ./...` and `go vet -tags=no_jsparser,no_playwright ./...` | pass |
| `go test -count=1 ./...` | pass, zero failing packages |
| `go test -count=1 -tags=sqlite_glebarez ./...` | pass, zero failing packages |
| `web/ui`: `vue-tsc --noEmit` | pass |
| `bash scripts/check-docs-coverage.sh` | `docs coverage: OK` |
| `go test ./api -run TestDocumentedErrorCodes` | pass |
| `gofmt` on the changed Go file | clean |

Known gaps in this environment, to be closed on the release host:

- `go test -race` cannot link here (the cgo toolchain for `runtime/cgo` is not
  installed), so the race set must run on Linux before the tag.
- The e2e suites need live Telegram credentials. Running them against a copy of
  production is exactly what starts a second poller, so they run on the release
  host with dedicated test credentials or are recorded as not run.
- `hugo` is not installed here, so the site build itself was not executed. The
  coverage script validates routes, commands, error codes and stale claims;
  `docs.yml` runs it plus the error-code test on every docs change.
- Docker 29.9.2 is available, but the three image builds and their smokes below
  have not been run.

## Gate A — release approval (before push, tag, publish)

1. Matrix on the release host, including the pieces that cannot run here:

   ```bash
   go build ./... && go vet ./... && go test -count=1 ./...
   go build -tags=no_jsparser,no_playwright ./...
   go test -count=1 -tags=sqlite_glebarez ./...
   go test -race ./core/... ./pkg/queue/... ./storage/...
   go test -count=1 -tags=e2e ./e2e/... ./e2e/telegram/...   # dedicated test creds
   (cd web/ui && node node_modules/vue-tsc/bin/vue-tsc.js --noEmit)
   (cd docs && hugo --minify --panicOnWarning)
   bash scripts/check-docs-coverage.sh
   ```

2. Upgrade rehearsal on a stopped, checkpointed copy of production (schema 3 →
   5), with `telegram.token` and the userbot settings blanked in the copy's
   config so no second poller or MTProto session starts:

   ```bash
   docker stop saveany-bot-v1
   sqlite3 "$COPY/saveany.db" "PRAGMA wal_checkpoint(TRUNCATE); PRAGMA integrity_check;"
   # count users / watch_chats / saved_file_dedups / telegram_saved_files / task_records
   # run fork.3 against the copy, then re-count and assert schema 5 and saveany.db.pre-v3
   ```

   Compare the counts before any smoke test seeds rows. The rehearsal uses a
   local storage only.

3. Crash-loop drill: force a failure after the migration, confirm the process
   exits, restore `saveany.db.pre-v3`, start fork.2 and verify it boots at
   schema 3 with the original counts. Record the commands.

4. Image smokes on the built tags:

   - main: UI asset 200, `ffmpeg -version`, `yt-dlp --version`.
   - micro and pico: `/api/v1/meta` with `curl -f`, plus a local upload through
     `testenv` on a separate data dir.

5. **Ask for release approval.** Then and only then: push `main`, tag
   `v1.1.0-fork.3`, watch `Build Release` and `Build Docker` (main, micro, pico,
   multi-arch) to green, confirm the release is non-prerelease and tagged
   `latest`, and confirm `GET /api/v1/system/update` sees it.

## Gate B — production approval (before switching)

1. **Ask for production approval.**
2. Stop `saveany-bot-v1`, checkpoint the WAL, back up the live data dir
   (including the automatic `saveany.db.pre-v3` snapshot) and keep the previous
   image tag.
3. Switch the compose image to `v1.1.0-fork.3`, start it, and verify with
   failing checks only:

   ```bash
   ssh root@160.30.113.48 'curl -fsS http://127.0.0.1:8080/health'
   # /run/sab-token does not exist in this deployment: the process token is
   # printed once at boot, so read it from the log of the new start.
   ssh root@160.30.113.48 'T=$(docker logs saveany-bot-v1 2>&1 | grep -o "token=[A-Za-z0-9_-]*" | tail -1 | cut -d= -f2); \
     curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8080/api/v1/meta | jq -e ".schema_version==5"'
   ```

   Then, in the console: bot initialised with the real token, userbot session
   intact, row counts match the pre-upgrade numbers, save + dedup repeat +
   `/history` counts, and the destructive routes still refuse without an
   explicit `web.api_token` — production currently runs with `web.api_token`
   empty, so delete/copy/move answer `403 not_configured` until an operator sets
   one (`web.owner_chat_id` is unset too, so the owner falls back to the first
   whitelisted user by `users.id`).
4. Record `reports/release-fork.3.md`: matrix results, rehearsal and crash-loop
   evidence, image digests, production verification and the rollback command.
5. Leave the previous image and the pre-upgrade backup on the host; mark phase
   7 done in `plan.md`.

## Rollback (rehearsed in step 3)

```bash
docker stop saveany-bot-v1
mv "$DATA_DIR" "$DATA_DIR.failed-fork.3"
cp -a "$DATA_DIR.pre-fork.3" "$DATA_DIR"
# previous image (fork.2, schema 3), then start
```

Schema 5 is irreversible for fork.2: the older binary refuses a newer
`schema_migrations` row, so the file itself must go back. The full runbook is
`docs/fork/cutover-v1.1.0.md`.

## Residual risks to record in the release notes

- Telegram copy and move are not atomic: they copy, then delete, and a failed
  delete leaves both copies and is reported instead of silently retried.
- Telegram album entries are capped at 10 items per media group; an oversized
  video is split into several messages recorded as one unmapped path, which
  delete/copy/move refuse with `not_supported`.
- Parser plugins are trusted code. The egress policy blocks loopback, private
  and metadata addresses, and it is a mitigation, not a sandbox.
- S3 has no list/read: an S3 storage cannot be a transfer source or browsed as a
  directory.
- The image entrypoint does not forward CLI arguments, so Docker deployments use
  environment variables (`SAVEANY_FORK_DB`, `SAVEANY_DB_PATH`, `SAVEANY_DATA_DIR`,
  `SAVEANY_LISTEN`).
