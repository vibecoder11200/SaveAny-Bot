---
title: "migrate-upstream-v1.1.0"
description: "Merge upstream SaveAny-Bot v1.1.0 into the fork: adopt the lifecycle rewrite, renumber the schema to v3, integrate merge-forward and web upload, and release v1.1.0-fork.1."
status: completed
priority: P1
effort: "56h (~7d)"
branch: "migrate/upstream-v1.1.0 (created from main in Phase 1)"
tags: [migration, telegram-bot, go, sqlite, upstream-merge, web-upload, merge-forward, release]
created: 2026-12-25
---

# migrate-upstream-v1.1.0

## Overview

The fork last merged upstream `9ecb6ca` (`v1.0.0-beta.9`, 2026-11-17). Upstream is now `e9d5a93` (`v1.1.0`, 2026-12-21): 27 commits, 147 files, +6,200/−1,192 lines. The delta includes a task-lifecycle rewrite, a web local-upload feature, per-user merge-forward batching, parser fallback/plugin POST, yt-dlp path/cookies settings, storage timeout/escaping fixes, API auth hardening, and a broad dependency bump.

A trial merge of `upstream/main` into the fork was executed in a scratch worktree. It produced 11 conflicted files and, after resolution plus two upstream-test fixes, passed build, vet, unit tests (both SQLite drivers), and the e2e suites on Windows. The trial proved the merge is tractable; the four semantic risks are: the schema-version collision (upstream claims v2, the fork already uses v2), the `core/lifecycle.go` rewrite, the two skip sentinels, and merge-forward threading through the fork's batch path.

Research report: [reports/researcher-261226-upstream-drift-beta9-to-v1.1.0.md](./reports/researcher-261226-upstream-drift-beta9-to-v1.1.0.md).

## Goals

| # | Goal | Priority |
|---|------|----------|
| 1 | `migrate/upstream-v1.1.0` builds and vets with all 11 conflicts resolved, including the upstream lifecycle adoption and schema v3 | P1 |
| 2 | Fork semantics preserved: 3-layer dedup, `/history` + `/purge`, watch extensions/catch-up, ops commands, guards, SkipLarge reporting, forum topics, resend, importer | P1 |
| 3 | Upstream features integrated: merge-forward (interactive), web local upload, parser fallback + `postJSON`, yt-dlp path/cookies, storage fixes, artifact cleanup | P1 |
| 4 | Production DB (schema 2) upgrades to schema 3 on a copy with backup + rollback proven; `GET /api/v1/meta` reports 3 | P1 |
| 5 | Full Windows matrix green: build/vet, both SQLite drivers, tag builds, e2e API + Telegram | P1 |
| 6 | Docs updated (fork + upstream en/zh) and release `v1.1.0-fork.1` with UI-embedded binaries and main/micro/pico images | P2 |
| 7 | Merge-forward stays interactive-only; watch batching is explicitly deferred to a follow-up plan | P2 |
| 8 | Post-cook review exits with zero Critical/High findings | P1 |

## Phases

| # | Phase | Effort | Depends on | Status |
|---|-------|--------|------------|--------|
| 1 | [Merge & Conflict Resolution](./phase-01-start.md) | 9h | — | Done |
| 2 | [Core Lifecycle & Cleanup](./phase-02-core-lifecycle-and-cleanup.md) | 6h | 1 | Done |
| 3 | [Merge-Forward Integration](./phase-03-merge-forward-integration.md) | 6h | 1 | Done |
| 4 | [Web Upload Integration](./phase-04-web-upload-integration.md) | 6h | 1 | Done |
| 5 | [Upstream Fix Verification](./phase-05-upstream-fix-verification.md) | 5h | 1 | Done |
| 6 | [Test Matrix & Windows](./phase-06-test-matrix-and-windows.md) | 4h | 2, 3, 4, 5 | Done |
| 7 | [Production DB Rehearsal](./phase-07-production-db-rehearsal.md) | 5h | 6 | Done (synthetic; production copy is a cutover precondition) |
| 8 | [Docs & Release](./phase-08-docs-and-release.md) | 7h | 6, 7 | Done (released `v1.1.0-fork.1`; micro/pico pushes remain manual) |
| 9 | [Post-Cook Review](./phase-09-post-cook-review.md) | 8h | 8 | Done (no open Critical/High; final matrix green) |

## Dependencies

- **Branch topology:** create `migrate/upstream-v1.1.0` from `main` (HEAD `67bec85`). `main` stays untouched until Phase 8's user-gated merge. The trial tree at `D:/tmp/sab-merge-test` is reference evidence only; Phase 1 redoes the merge in-repo.
- **Phase 1 is the integration spine.** It resolves all textual conflicts and adopts `core/core.go` + `core/lifecycle.go`, schema v3, Telegram skip composition, and the fork's batch-path merge.
- **Parallel group after Phase 1:** Phases 2, 3, 4, 5 have disjoint file ownership:
  - Phase 2: `core/lifecycle.go`, `core/core.go`, `core/resume/resume.go`, `app/`, `common/tdler/`, `client/relay/`, `common/upload/upload.go`, `api/tasks.go`, `storage/telegram/` tests. Phase 2 also runs the DB migration tests.
  - Phase 3: `client/bot/handlers/media*.go`, `config.go`, `utils/shortcut/tftask.go`, `utils/ruleutil/rule.go`, `utils/msgelem/storage.go`, `pkg/tcbdata/`, `api/types.go`, `api/users.go`, `database/model.go`, i18n.
  - Phase 4: `api/uploads.go`, `api/factory.go`, `api/router.go`, `api/progress.go`, `common/upload/staging.go`, `core/tasks/localupload/`, `pkg/taskspec/`, `config/config.go`, `settings/`, `web/ui/`. Read-only over Phase 2's lifecycle/resume/upload files; report defects instead of editing.
  - Phase 5: `parsers/`, `core/tasks/ytdlp/`, `config/ytdlp.go`, `storage/{webdav,alist,local}/`, `api/auth.go`, `api/update.go`, `client/bot/bot.go`, `client/middleware/recovery/`.
- **Phase 6 is the join gate:** no matrix run before Phases 2–5 are done. Phase 1 applies the known Windows portability fix to `e2e/task_test.go` (owned there); Phase 6 only runs the matrix. Phase 2 owns `app/cleanup_test.go`, `storage/telegram/upload_limit_test.go`, and the DB migration tests.
- **Phase 7** needs the green build from Phase 6 and the user's production DB copy. **Phase 8** is user-gated for push/tag. **Phase 9** is mandatory before reporting done.

## Locked Decisions

| # | Decision | Choice |
|---|----------|--------|
| 1 | Production DB | v1 fork, schema 2 (importer already run) |
| 2 | Integration | Merge `upstream/main` into `migrate/upstream-v1.1.0`, then merge to `main` |
| 3 | Feature scope | All upstream features (merge-forward, web upload, parser fallback/POST, yt-dlp settings, storage fixes, lifecycle cleanup, deps) |
| 4 | Schema collision | Fork keeps v2; upstream's step becomes v3; `CurrentSchemaVersion = 3` |
| 5 | Core lifecycle | Adopt upstream `core/lifecycle.go` + `core.go`; re-apply fork `StartTime` and `ErrQueueClosed` record retention |
| 6 | SkipLarge | Keep `ErrSkippedLarge` for configured skips; map required uploads to `ErrUploadSkipped` |
| 7 | Watch + merge-forward | **Deferred**; watch batching unchanged in this plan |
| 8 | Cancellation hook | Upstream behavior: queued cancellation cleans artifacts, does not run the TaskCancel hook |
| 9 | Docs | Update fork docs and upstream en/zh docs for the fork's schema/features |
| 10 | Release | Tag `v1.1.0-fork.1`; build binaries + main/micro/pico images; UI embedded |
| 11 | Production check | Dry-run schema 2→3 on a DB copy, backup, rollback SQL |
| 12 | Web UI | Build `web/ui` and embed in the main binary/image |
| 13 | MergeBatch callback | Fix `msgelem.BuildAddSelectStorageKeyboard` to copy `MergeBatch`; test through the keyboard round-trip |
| 14 | Upstream DB adoption | Add an idempotent `EnsureForkSchema` on boot so an upstream v1.1.0 DB (schema 2) gains fork tables/columns instead of failing |
| 15 | Prerelease tag | Publish `v1.1.0-fork.1` as a non-prerelease release so `ghselfupdate` can see it |
| 16 | Cutover runbook | Include a copy→switch production runbook with verification and rollback in Phase 8 |
| 17 | Release push | After approval, push commit + tag; Actions builds binaries and the main image; micro/pico built/pushed manually |
| 18 | Production upgrade mode | Copy the data dir to a new path, upgrade there, switch the service; keep the old dir for instant rollback |
| 19 | Upload limit | `web.max_upload_size_mb = 4096` |

## Success Criteria

- [ ] `go build ./...`, `go build -tags=no_jsparser,no_playwright ./...`, `go build -tags=sqlite_glebarez ./...`, `go vet ./...` green on Windows
- [ ] `go test ./...` and `go test -tags=sqlite_glebarez ./...` green; `go test -tags=e2e ./e2e/...` and `./e2e/telegram/...` green
- [ ] Merge-forward demonstrable: 3 media in one window → one batch with subdirectory; single → plain save; rules `IS-ALBUM` route merged files; dedup/SkipLarge apply; watch unchanged
- [ ] Web upload demonstrable: `POST /api/v1/uploads` stages and saves to local + Telegram; cancel/delete cleans staging; SkipLarge required upload fails; size/path/auth errors correct
- [ ] Production DB copy upgrades 2→3, `GET /api/v1/meta` reports 3, counts unchanged, rollback restored
- [ ] Docs en/zh + `docs/fork/` reflect v1.1.0 fork behavior (schema 3, upload, merge-forward, watch unchanged)
- [ ] `v1.1.0-fork.1` built: UI present, main has ffmpeg/yt-dlp, micro/pico boot and serve the API
- [ ] Phase 9 exits with zero open Critical/High findings and a green matrix

## Red Team Review

### Session — 2026-12-26
**Reviewers:** 4 parallel code-reviewer agents (Security Adversary, Failure Mode Analyst, Assumption Destroyer, Scope & Complexity Critic). Tier: 9 phases.
**Findings:** 12 accepted (6 High, 3 Medium, 2 Low, 1 note), 0 rejected; all findings carried `path:line` evidence.
**Disposition:** all 12 accepted by the user; applied to Phases 1–8.

| # | Finding | Severity | Applied To |
|---|---------|----------|------------|
| 1 | `msgelem.BuildAddSelectStorageKeyboard` drops `MergeBatch`; merge-forward degrades in the storage-picker flow | High | Phase 3 (fix + keyboard round-trip test) |
| 2 | Upstream v1.1.0 DB (schema 2) booted by the fork skips fork tables; boot/runtime failure | High | Phase 1 (`EnsureForkSchema`) + Phase 7 rehearsal |
| 3 | `v1.1.0-fork.1` is marked prerelease; `ghselfupdate.DetectLatest` skips it | High | Phase 8 (workflow override + verification) |
| 4 | Phase 4's e2e runs before the Windows path fix owned by Phase 6 | High | Phase 1 applies the e2e fix; Phase 4 only runs |
| 5 | Phases 2 and 4 overlap on lifecycle/resume/upload files | High | Phase 2 owns; Phase 4 read-only |
| 6 | Phase 5 runs the full suite inside the parallel group; race check optional | High | Phase 5 package-scoped only; Phase 6 race required |
| 7 | Cancel in the interrupted→Queued window skips artifact cleanup | Medium | Phase 2 (worker post-`Done` cleanup + test) |
| 8 | Plan uses non-existent `/api/v1/info`; actual endpoint is `/api/v1/meta` | Medium | Plan, Phases 7–8, report |
| 9 | No test proves migration v3 adds `merge_forward` to a v2 DB | Medium | Phase 1 test + Phase 2 run |
| 10 | UI output is `web/dist`, not `web/ui/dist` | Low | Phases 4, 8 |
| 11 | `semver.ParseTolerant` does not exist | Low | Phase 8 (`semver.Parse`) |
| 12 | Docker workflow hardcodes `ghcr.io/krau` | Note | Phase 8 risk note (manual image tag) |

### Whole-Plan Consistency Sweep
- Files reread: plan.md + all 9 phase files after application.
- Decision deltas checked: schema v3, EnsureForkSchema, MergeBatch copy, prerelease workflow, Phase 1/4/6 ownership, race gate, `/api/v1/meta`, `web/dist`.
- Unresolved contradictions: 0.


## Validation Log

### Session 1 — 2026-12-26
**Trigger:** post-red-team validation of the migration plan; four operational decisions remained.
**Questions asked:** 4

#### Questions & Answers

1. **[Scope]** Include a cutover runbook in Phase 8?
   - Options: Yes (stop, backup DB+WAL, copy, switch, verify, rollback) | No (Phase 7 rehearsal is enough)
   - **Answer:** Yes
   - **Rationale:** the copy→switch decision needs an executable production runbook, not only a rehearsal transcript.

2. **[Release]** Who pushes the release?
   - Options: Commit/tag local only | Push tag for GitHub Actions binaries + push Docker images | Local binary/image builds only
   - **Answer:** Push tag for GitHub Actions binaries; push Docker images too
   - **Rationale:** the fork repo's workflows must be corrected to target the fork registry before the tag push; images remain a manual step for micro/pico.

3. **[Risk]** How is production upgraded?
   - Options: Copy to a new data dir then switch | In-place with backup
   - **Answer:** Copy to a new data dir then switch
   - **Rationale:** instant rollback to the untouched old dir; matches the Phase 7 rehearsal.

4. **[Architecture]** Web upload size limit?
   - Options: 4096 MB (upstream default) | 8192 MB | 1024 MB
   - **Answer:** 4096 MB
   - **Rationale:** keep the upstream default; configurable per instance.

#### Confirmed Decisions
- Cutover runbook: included in Phase 8 (`docs/fork/cutover-v1.1.0.md`).
- Release: user-approved tag push; Actions builds binaries/main image; micro/pico manual.
- Production mode: copy→switch; old data dir retained.
- `web.max_upload_size_mb`: 4096.

#### Action Items
- [x] Phase 7: add copy→switch + rollback rehearsal steps.
- [x] Phase 8: add the cutover runbook, fix the release/Docker workflows, record the Actions push path.
- [x] Phase 4/8: confirm the 4096 MB default.

#### Impact on Phases
- Phase 7: copy→switch service rehearsal and rollback added.
- Phase 8: cutover runbook; `build-release.yml` prerelease fix; `build-docker.yml`/`promote-docker.yml` fork registry fix; Actions push + fallback.
- Plan: decisions 16–19 recorded; effort 56h.

### Verification Results
- **Tier:** Full (9 phases)
- **Claims checked:** 34
- **Verified:** 34 | **Failed:** 0 | **Unverified:** 0
- **Evidence highlights:** `/api/v1/meta` is the only schema endpoint (`api/router.go:42`, `api/meta.go:44`); `ghselfupdate@v1.0.2` skips prereleases (`detect.go:28`); `build-release.yml:29` marks `-` tags prerelease; `build-docker.yml:10` and `promote-docker.yml:41` hardcode `krau/saveany-bot`; `msgelem/storage.go:36-68` drops `MergeBatch`; `EnsureWatchChatUniqueIndex` selects the merged `WatchChat` model (`database/chat.go:114-116`); trial merge build/vet/unit/e2e green; `web/embed.go:5` embeds `dist`, Vite outputs `../dist`; `semver.Parse` is the repo API; `e2e/task_test.go:77-80` hardcodes `/`.

### Whole-Plan Consistency Sweep
- Files reread: `plan.md`, `phase-01` … `phase-09`, the research report.
- Decision deltas checked: 19 locked decisions + 12 red-team findings + 4 validation answers.
- Reconciled stale references: `/api/v1/info`, `web/ui/dist`, `semver.ParseTolerant`, Phase 1/4/6 ownership, race gate — remain only in the Red Team findings table as historical references; all instructions use the corrected terms.
- Unresolved contradictions: 0.

## Post-Cook Protocol (MANDATORY)

After Phases 1–8, Phase 9 runs before reporting done: (a) four parallel code-reviewer lenses on `git diff 9ecb6ca..HEAD` — Security Adversary, Failure Mode Analyst, Assumption Destroyer, Scope/Complexity — each with file:line evidence; (b) adjudicate and fix all Critical/High; (c) behavior-preserving simplifier pass; (d) one focused failure-mode re-review of the simplifier diff; (e) re-run the full matrix; (f) final report. See [phase-09-post-cook-review.md](./phase-09-post-cook-review.md).

<!-- slug: migrate-upstream-v110 -->

### Session 2 — 2026-12-26 (cook execution)

**Branch:** `migrate/upstream-v1.1.0` (merge commit `0b31efd`; integration commits follow).

**Matrix (Windows, `-count=1`, after the last edit):**

| Command | Result | Time |
|---------|--------|------|
| `go build ./...` | PASS | 5s |
| `go build -tags=no_jsparser,no_playwright ./...` | PASS | 7s |
| `go build -tags=sqlite_glebarez ./...` | PASS | 12s |
| `go vet ./...` | PASS | 3s |
| `go test ./...` | PASS | 24s |
| `go test -tags=sqlite_glebarez ./...` | PASS | 27s |
| `go test -tags=e2e ./e2e/...` | PASS | 32s |
| `go test -tags=e2e ./e2e/telegram/...` | PASS | 10s |
| `go test -race ./core/... ./pkg/queue/... ./storage/telegram/...` | PASS | 167s |

- Windows process-signal restart e2e skips with a documented `runtime.GOOS == "windows"` guard (`e2e/resume_process_test.go:21,31`); not a failure.
- `go generate` output was not produced; enum headers untouched (policy: not part of the gate).
- Upload e2e (`TestUploadTask`) plus `TestDirectLinksTask` pass with the failure-safe cleanup.
- Web UI: `vite build` (output `web/dist`) and `vue-tsc --noEmit` pass.

### Session 3 — 2026-12-26 (production cutover)

The production DB turned out to be a **v0-era fork** (`saveany-bot:0.68.3-fork`,
no `schema_migrations`), not the v1 schema-2 install assumed in decision #1. The
v0 importer path was used (`--fork-db`), rehearsed on a copy, then switched live.

- Import: users 5, watches 3 (cursors intact), dedup 2314, telegram_saved 2735,
  storages 6, `storage_name_skips=0`, schema 3.
- Live: `1.1.0-fork.2`, `/api/v1/meta` schema 3, integrity ok, bot initialized.
- Old container stopped and kept; backup `/opt/saveany-bot.v0-backup-20261226-093852`.
- Manual follow-up: userbot re-login in the web console, then one restart for the
  watch catch-up. Transcript: `reports/phase-07-production-cutover.md`.
