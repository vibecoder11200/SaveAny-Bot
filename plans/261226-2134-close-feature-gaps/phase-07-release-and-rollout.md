---
phase: 7
title: "Release & Rollout"
status: pending
priority: P1
effort: "1.5d"
dependencies: [2, 3, 4, 5, 6]
---

# Phase 7: Release & Rollout

## Goal

Ship the finished work as `v1.1.0-fork.3` and roll it out to production with a rehearsed 3 → 5 upgrade, an automatic pre-migration snapshot, and a tested crash-loop rollback.

## Gate

**This phase requires the user's explicit go-ahead twice:** once before tagging/publishing and once before switching production. Planning and cooking stop at each gate; no push, tag, or production change happens without it.

## Context & evidence

- Production runs `1.1.0-fork.2` at schema 3 (`plans/261225-2020-migrate-upstream-v110/reports/phase-07-production-cutover.md`); the old v0 container and `/opt/saveany-bot.v0-backup-20261226-093852` are kept.
- Docker workflow publishes main/micro/pico per tag (`.github/workflows/build-docker.yml`); fork tags stay non-prerelease (`.github/workflows/build-release.yml`).
- Schema 5 refuses older binaries (`database/migration.go:84-97`); the updater applies migrations in place (`api/update.go:107-145`, `update.go:116-133`) — phase 4 adds the automatic pre-migration snapshot and gates both update paths on it.
- A rehearsal against a copy that still holds the real bot token/userbot session starts a second poller (`409`) and duplicates the MTProto auth key (`AUTH_KEY_DUPLICATED`); the prior cutover blanked the token for exactly this reason.
- `/health` is public; `/api/v1/meta` is not, and `curl -sS` exits 0 on 401 — release checks must use `-f` and assert the body.

## Files to Create / Modify

- Modify: `docs/fork/cutover-v1.1.0.md` (schema 5 steps, snapshot/rollback), `README.md` (version/notes if applicable)
- Create: `reports/release-fork.3.md` (under this plan directory)
- No source changes unless verification finds a regression.

## Tasks & Steps

1. **Matrix on the final tree** (before the tag): `go build ./...` + `no_jsparser,no_playwright` + `sqlite_glebarez`; `go vet`; `go test ./...` both drivers; e2e API + Telegram; race set; `web/ui` typecheck and Playwright; docs build and the coverage script.
2. **Upgrade rehearsal** on a **stopped, checkpointed** copy: `docker stop`, `PRAGMA wal_checkpoint(TRUNCATE)`, copy the data dir, then blank `telegram.token` and all userbot credentials in the copy's config (no second poller/session). Verify counts **before** any test tooling: users/watch/storages/dedup/tg-saved rows, `integrity_check`. Run fork.3 against the copy with the blanked config, assert schema 5 and identical counts, then upload/dedup/history smoke with a local storage only.
3. **Crash-loop drill**: force a failure after migration (e.g. temporarily invalid config), confirm the process exits, restore the automatic `saveany.db.pre-v5` snapshot, start fork.2, and verify schema 3 boots. Record the commands.
4. **Image smoke**: main image (UI asset 200, `ffmpeg -version`, `yt-dlp --version`), micro and pico (`/api/v1/meta`, a local upload through `testenv` with a separate data dir). Fix forward on a new build if anything fails.
5. **Ask for release approval**, then commit/push `main`, tag `v1.1.0-fork.3`, watch `Build Release` and `Build Docker` (three variants, multi-arch) to green; verify the release is non-prerelease/`latest` and `/api/v1/system/update` sees it.
6. **Ask for production approval**, then: stop `saveany-bot-v1`, checkpoint and back up the live data dir (plus the automatic snapshot inside it), switch the compose image to fork.3, start, and verify with failing checks: `curl -f`, `jq -e '.schema_version==5'`, `/health`, bot initialisation log, userbot session intact, save + dedup repeat + `/history` counts, and the destructive-route token requirement.
7. Record `reports/release-fork.3.md`: matrix, rehearsal/crash-loop evidence, image digests, production verification, rollback command, and residual risks (Telegram album limits, S3 copy+delete window, parser egress trust).
8. Update the plan status and leave the previous image and the pre-upgrade backup on the host.

## Verification

```bash
# release tree
go build ./... && go vet ./... && go test -count=1 ./...
go test -count=1 -tags=sqlite_glebarez ./...
go test -count=1 -tags=e2e ./e2e/... ./e2e/telegram/...
go test -race ./core/... ./pkg/queue/... ./storage/...
cd web/ui && node node_modules/vue-tsc/bin/vue-tsc.js --noEmit
# production (token read from the running container's settings, not $TOKEN)
ssh root@160.30.113.48 'curl -fsS http://127.0.0.1:8080/health'
# The container has no /run/sab-token; the token is printed once at boot.
ssh root@160.30.113.48 'T=$(docker logs saveany-bot-v1 2>&1 | grep -o "token=[A-Za-z0-9_-]*" | tail -1 | cut -d= -f2); curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8080/api/v1/meta | jq -e ".schema_version==5"'
```

## Acceptance Criteria

- [ ] The full matrix is green on the release tree; UI and docs checks pass.
- [ ] The rehearsal uses a stopped, checkpointed, credential-blanked copy; row counts are compared before any seeding; no second poller/session is started.
- [ ] A forced post-migration crash is recovered from the automatic snapshot with fork.2 at schema 3.
- [ ] `v1.1.0-fork.3` is published non-prerelease with the three image variants; the updater sees it; image smokes pass.
- [ ] Both approval gates were explicitly granted before tag and before production.
- [ ] Production reports schema 5 via a failing check, counts match, bot/userbot work, and save/dedup/history smokes pass.
- [ ] `reports/release-fork.3.md` contains matrix, upgrade/crash-loop evidence, digests, rollback and residual risks.

## Risks & Rollback

- Schema 5 is irreversible for fork.2; the automatic snapshot is the rollback mechanism and is rehearsed.
- Telegram copy/move remain non-atomic (album moves forward then delete); a failed delete leaves both copies and is reported.
- Destructive browser operations require an explicit token; the UI confirms every delete.
- Rollback: stop the new container, restore the pre-migration snapshot, start fork.2, verify schema 3 and counts.
