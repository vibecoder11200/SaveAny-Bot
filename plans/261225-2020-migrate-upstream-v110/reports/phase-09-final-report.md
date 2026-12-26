# Phase 9 — post-cook final report

Branch: `migrate/upstream-v1.1.0`
Merge commit: `0b31efd` (parents `67bec85` fork main, `e9d5a93` upstream v1.1.0)
Review-fix commits: `c7d2399` (image fixes), `f692f3a` (Critical/High + cheap Mediums),
`c51000e` (simplifier pass)

## Review

Four parallel lenses ran over `git diff upstream/main..HEAD` and the upstream side of
the resolved files. Findings, dispositions and evidence live in
[review-findings.md](./review-findings.md).

| Severity | Found | Fixed | Deferred |
|----------|-------|-------|----------|
| Critical | 1 | 1 | 0 |
| High | 5 | 5 | 0 |
| Medium | 14 | 13 | 1 (M9 resume-bitmap fsync) |
| Low | 9 | 5 | 2 (L2 publish TOCTOU, L4 Windows separators, L9 live-album flush) |

- User decision (H5): reversed the fork's `ErrQueueClosed` record retention. The
  watch cursor only advances on resolution, so catch-up re-fetches; upload staging
  is removed when the enqueue report fails. The retention test now asserts deletion.
- Simplifier pass found a real regression in the first catch-up fix (catch-up and
  the shared intake both claimed the message ID, dropping every backfilled message).
  The duplicate claim was removed; the focused re-review verified no drop and no
  double-process, and the e2e watch catch-up test passes.
- Remaining Medium/Low are documented residuals, not open Critical/High.

## Matrix (final tree, `-count=1`)

| Command | Result | Time |
|---------|--------|------|
| `go build ./...` | PASS | 5s |
| `go build -tags=no_jsparser,no_playwright ./...` | PASS | 7s |
| `go build -tags=sqlite_glebarez ./...` | PASS | 9s |
| `go vet ./...` | PASS | 2s |
| `go test ./...` | PASS | 18s |
| `go test -tags=sqlite_glebarez ./...` | PASS | 30s |
| `go test -tags=e2e ./e2e/...` | PASS | 29s |
| `go test -tags=e2e ./e2e/telegram/...` | PASS | 9s |
| `go test -race ./core/... ./pkg/queue/... ./storage/telegram/...` | PASS | 26s |

## Artifacts

- `saveany-bot.exe` 1.1.0-fork.1 (CGO 0, UI embedded, built from `c51000e`, sha256 `a19958f4967ec5b7`): `/api/v1/meta` reports
  `version 1.1.0-fork.1`, `schema_version 3`; UI served; web upload completes.
- Images (local, not pushed): `ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.1`,
  `…-micro`, `…-pico`.
  - main: UI + ffmpeg 9.1 + yt-dlp 2026.12.12; web upload to local storage completes.
  - micro/pico: API on a fresh named volume; web upload completes; pico seeds `/data`
    for uid 65534 and both work from `/data`.
### Published release (user-approved full release)

- `main` merged (`961f16d`) and pushed; tag `v1.1.0-fork.1` pushed.
- GitHub Actions `Build Release` and `Build and Publish Docker Image` both green
  for the tag (binaries on all 5 targets + multi-arch main image).
- Release: https://github.com/vibecoder11200/SaveAny-Bot/releases/tag/v1.1.0-fork.1
  — 10 assets, `prerelease=false`, `latest=true`.
- ghcr.io/vibecoder11200/saveany-bot tags: `1.1.0-fork.1`, `1.1`, `latest`, `sha-961f16d`.
- `GET /api/v1/system/update` on the release binary fetched the release and a
  suitable asset (`No suitable asset` only for the older non-fork releases).
- Incident: `changelogithub` ran after the release action and re-flagged the
  release prerelease. Corrected with `gh release edit --prerelease=false --latest`;
  the workflow now runs the same edit for `-fork` tags after changelogithub.
  micro/pico images remain local (manual push not authorized).

## Residual risks / open items

1. **Production cutover — done 2026-12-26.** The live DB was the v0-era fork
   (no `schema_migrations`), so the `--fork-db` importer path was used; it was
   rehearsed on a copy and switched live to `1.1.0-fork.2` (users 5, watches 3,
   dedup 2314, tg_saved 2735, storages 6, schema 3, integrity ok). Old container
   and `/opt/saveany-bot.v0-backup-20261226-093852` kept for rollback. Remaining
   manual step: userbot re-login in the web console, then one restart for watch
   catch-up. Transcript: [phase-07-production-cutover.md](./phase-07-production-cutover.md).
2. **gotd 0.180 real-client behavior** — unit/e2e fakes cannot cover every Telegram
   RPC shape; smoke the release image with a test bot before announcing.
3. **micro/pico images** — built and smoke-tested locally; not pushed (manual step).

### Post-release fixes (not in `v1.1.0-fork.1`)

Four deferred findings were fixed after the tag, on `main`:

- **M9** resume-bitmap durability: the data file is synced before a block marker is
  persisted (`TestBitmapRequiresDataSyncBeforeMarking`).
- **L2** local no-replace TOCTOU: striped lock around the fallback
  `Lstat`+`Rename` (`TestPublishNoReplaceSerializesFallback`).
- **L4** Windows separators: local storage returns slash-form paths
  (`TestLocalSaveReturnsSlashPath`).
- **L9** catch-up flush: only buffers containing backfill members are force-flushed
  (`TestFlushChatOnlyFlushesCatchUpBuffers`).

A `v1.1.0-fork.2` tag from current `main` would ship these.
