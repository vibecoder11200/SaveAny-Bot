---
title: "Plan: migrate-upstream-v1.1.0 (fork merge of upstream v1.1.0)"
date: 2026-12-26
summary: "Hard-mode ak:plan for merging upstream SaveAny-Bot v1.1.0 (e9d5a93, 27 commits since the fork's last merge at beta.9/9ecb6ca) into the fork. A trial merge proved 11 textual conflicts and a green Windows matrix after resolution. The plan adopts upstream's core lifecycle, renumbers the schema to v3, composes the skip sentinels, integrates merge-forward (interactive only; watch deferred) and web upload, adds EnsureForkSchema for upstream-created DBs, and fixes the prerelease tag/Docker registry workflows for selfupdate. 4-lens red team: 12 findings accepted (6 High, 3 Medium, 2 Low, 1 note), all applied. Validation: 4 operational decisions recorded; 34 claims verified, 0 failed. Plan: 9 phases, 56h."
---

# Plan: migrate-upstream-v1.1.0 (fork merge of upstream v1.1.0)

Hard-mode `ak-plan` for merging upstream SaveAny-Bot `v1.1.0` (`e9d5a93`, 2026-12-21) into the fork, whose last upstream merge was `v1.0.0-beta.9` (`9ecb6ca`, 2026-11-17). The drift is 27 upstream commits / 147 files, including a task-lifecycle rewrite, web local upload, per-user merge-forward, parser fallback/postJSON, yt-dlp path/cookies, storage timeout/escaping fixes, API auth hardening, and dependency bumps.

A trial merge in a scratch worktree (`D:/tmp/sab-merge-test`) produced 11 conflicted files. Resolution: adopt upstream `core/lifecycle.go` + `core/core.go` and re-apply the fork's `StartTime` and `ErrQueueClosed` record retention; keep the fork watch intake; compose `ErrSkippedLarge` with `ErrUploadSkipped`; renumber upstream's schema step to v3; merge merge-forward through the fork batch path. After two upstream-test portability fixes, build, vet, unit (both SQLite drivers), and e2e passed on Windows.

Red-team (4 lenses) found 12 evidence-backed issues, all accepted and applied: `msgelem.BuildAddSelectStorageKeyboard` drops `MergeBatch`; an upstream-v1.1.0 DB (schema 2) would skip fork tables; `v1.1.0-fork.1` is marked prerelease and invisible to `ghselfupdate`; Phase 4/6 e2e ownership; Phase 2/4 file overlap; Phase 5 running the full suite inside the parallel group; interrupted-cancel cleanup window; `/api/v1/info` vs `/api/v1/meta`; missing v2→v3 migration test; `web/dist` path; `semver.Parse`; Docker registry hardcode.

Validation locked: production DB is fork schema 2; copy→switch cutover with runbook; tag `v1.1.0-fork.1` pushed for Actions binaries/main image, micro/pico manual; `web.max_upload_size_mb = 4096`; watch merge-forward deferred to a follow-up plan.

Plan: `plans/261225-2020-migrate-upstream-v110/plan.md`, 9 phases, 56h. Research report: `reports/researcher-261226-upstream-drift-beta9-to-v1.1.0.md`. No production code changed in this session.

> Historical work record — not durable authority. Prefer docs/specs/ADRs for current decisions.
