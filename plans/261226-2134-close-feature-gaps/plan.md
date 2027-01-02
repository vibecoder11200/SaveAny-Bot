---
title: "Close feature gaps: hardening, correctness, storage capabilities"
description: "Fix the audited P0/P1 defects, add per-user task ownership and full storage file operations, and publish complete docs."
status: in-progress
priority: P1
effort: 24d
tags: [bugfix, security, feature, docs, backend, frontend]
blockedBy: []
blocks: []
created: 2026-12-26
---

# Close feature gaps

## Overview

The v1.1.0-fork.2 audit (`plans/261225-2020-migrate-upstream-v110/reports/feature-gap-audit.md`) found one ungated binary-update path, process-wide task visibility, a dozen command-level defects, storage "Test"/saved-path bugs, and 50 undocumented API routes. This plan closes the requested batches A–F plus the audit's unbatched P0/P1 items and ships them as `v1.1.0-fork.3`.

## Scope decision

Delivered scope is batches A–F **plus** these audit findings that no batch covered, included because they are P0/P1 and the user asked to close all gaps:

| Item | Finding |
|---|---|
| P0-2 | Global `/tasks` visibility and cancel/retry (phase 4) |
| P0-3 | `/parser install` arbitrary JS (phase 1) |
| P0-5 | S3 endpoint/region validation (phase 1) |
| P1-2 | `/watch` succeeds without a userbot (phase 2) |
| P1-5 | `/rules preset` duplicates (phase 2) |
| P1-8 | `/save` quote handling (phase 2) |
| P1-12…P1-18 | Telegram Exists/conflict, rclone, alist, reload, CannotStream, save path (phase 3) |

Red-team decisions locked: explicit `web.owner_chat_id`; `owner_user_id` (not `user_id`) for task records; full Telegram album model; keep the web file browser; no S3 List/Read in this round.

## Goals

| # | Goal | Priority |
|---|------|----------|
| 1 | Only the configured owner can run `/update`/`/parser install`; user paths are rejected on traversal; JS egress is bounded | P1 |
| 2 | Command defects from the audit are fixed with a test each | P1 |
| 3 | Storage tests are truthful, saved paths are real, album saves are conflict-safe, and lifecycle/batch contracts are complete | P1 |
| 4 | Tasks carry `owner_user_id`; bot lists and cancel/retry are scoped; group prompts bind the requester | P1 |
| 5 | Delete/Copy/Move/Stat exist per backend with explicit 409/501 semantics, album-safe Telegram ledger, and a capability-aware browser | P1 |
| 6 | Docs cover every route and fork command, with a CI route-coverage check | P1 |

## Progress

Phases 1 to 6 are done and committed. `v1.1.0-fork.3` is published on
`vibecoder11200/SaveAny-Bot` (release plus `1.1.0-fork.3`, `-micro` and `-pico`
images) and production runs it: schema 5, counts unchanged, the automatic
`saveany.db.pre-v3` snapshot in place, userbot session intact and the updater
reporting no pending update. Evidence is in
[reports/release-fork.3.md](./reports/release-fork.3.md). One acceptance item is
still open because it needs a real Telegram message: the save + dedup repeat +
`/history` smoke.

A follow-up bug-fix batch (`v1.1.0-fork.4`, no schema change) corrected the
wording those smokes depend on: a dedup or size-policy skip now reports itself
as a skip, a task that saved nothing ends as `skipped`, and boot catch-up
announces a watched chat it could not backfill for a missing peer. Deployed to
production on 2027-01-03; see
[reports/release-fork.4.md](./reports/release-fork.4.md).

## Phases

| # | Phase | Status |
|---|-------|--------|
| 1 | [Security & Authorization](./phase-01-security-hardening.md) | Done |
| 2 | [Command Correctness](./phase-02-command-correctness.md) | Done |
| 3 | [Storage Reliability](./phase-03-storage-reliability.md) | Done |
| 4 | [Task Ownership](./phase-04-task-ownership.md) | Done |
| 5 | [Storage Capabilities](./phase-05-storage-capabilities.md) | Done |
| 6 | [Docs & Help](./phase-06-docs-and-help.md) | Done |
| 7 | [Release & Rollout](./phase-07-release-and-rollout.md) | Deployed as fork.3, then fork.4 (bot-path smoke pending) |

## Success Criteria

- [ ] Every accepted red-team finding is applied and every audit P0/P1 item is fixed or explicitly re-scoped
- [ ] Owner is explicit, logged at boot and resettable; task ownership uses `users.id` only and binds the prompt requester
- [ ] Schema upgrades write an automatic pre-migration snapshot; `EnsureForkSchema` repairs every probed model and fails when it cannot converge
- [ ] Telegram albums are modelled as media groups; deleting one path can never delete or orphan a sibling; unmappable rows report `not_supported`
- [ ] `go build ./...` (three variants), `go vet`, unit both drivers, e2e API + Telegram, race set, UI typecheck/Playwright, and docs build are green
- [ ] API route-coverage and documented-error-code checks run in CI
- [ ] Production upgrade 3 → 5 rehearsed on a stopped, credential-blanked copy, including a post-migration crash-loop rollback; released as `v1.1.0-fork.3`

## Dependencies

- Builds on `v1.1.0-fork.2` (schema 3).
- Phase ordering: 1 → 2 → 3 → 5 and 1 → 4; phase 6 documents final behavior; phase 7 ships it with explicit approval at tag and deploy.
- Schema: migration 4 adds `task_records.owner_user_id`; migration 5 adds the Telegram message/group ledger. Both land in one release, so the only released upgrade is 3 → 5 and the only rollback is the automatic pre-migration snapshot.

## Red Team Review

### Session — 2026-12-27
**Findings:** 15 (15 accepted, 0 rejected; 2 accepted as modified)
**Severity breakdown:** 4 Critical, 8 High, 3 Medium
**Reviewers:** Security Adversary (Fact Checker), Failure Mode Analyst (Flow Tracer), Assumption Destroyer (Scope Auditor), Scope & Complexity Critic (Contract Verifier)

| # | Finding | Severity | Disposition | Applied To |
|---|---------|----------|-------------|------------|
| 1 | Owner is unordered `ids[0]`, captured lazily, no reset | Critical | Accept (explicit `web.owner_chat_id`, fallback ordered, boot log) | Phase 1 |
| 2 | `OwnerID` mixes `users.id` with Telegram IDs; group prompt binds the clicker, not the requester | Critical | Accept (`owner_user_id`, constructor-enforced, requester in `tcbdata`) | Phase 4 |
| 3 | Schema bump unbootable on fork.2; `EnsureForkSchema` cannot repair `TaskRecord`; updater applies without backup | Critical | Accept (auto pre-migration snapshot, repair every model, converge-or-fail) | Phase 4, 7 |
| 4 | Telegram album ledger cannot map paths to message ids; send results discarded; API has no client | Critical | Accept (media-group tables, send recorder, per-item mapping, client resolver, 501 when unmapped) | Phase 5 |
| 5 | `SaveWithProgress`/batch contracts incomplete; `saveOnce` would silently disable native progress | High | Accept (5 call sites, batch returns paths, prefer progress) | Phase 3 |
| 6 | Storage identity re-resolved by name; fail-closed `Exists` breaks healthy saves; reload leaks closers | High | Accept (bind ID at Init, propagate bookkeeping errors, refcount/grace close) | Phase 3 |
| 7 | Alist/Rclone check-then-write overwrite silently; S3 move has no intent and contradicts 409 semantics | High | Accept (no-clobber temp+rename/`--ignore-existing`, move intents, 409 unless overwrite) | Phase 3, 5 |
| 8 | Traversal "reject" contradicts sanitizer (drops `..`); preset/API writes unsanitized | High | Accept (`ContainsTraversal`, reject everywhere, document) | Phase 1, 2 |
| 9 | Destructive API: process token, no audit, directory delete recursive on WebDAV | High | Accept (explicit token, audit log, reject directory deletes) | Phase 5 |
| 10 | Path-keyed dedup purge misses legacy pre-rename rows and is cross-user; dedup skip without `Exists` | High | Accept (per-path purge/report, `Exists` verification before skip, ledger upsert) | Phase 5 |
| 11 | Rehearsal on a live-token copy duplicates poller/MTProto session; checks count after seeding | High | Accept (stop+checkpoint, blank credentials, counts before seeding) | Phase 7 |
| 12 | Release/deploy lacked the explicit approval gate; schema check could pass on 401 | High | Accept (two gates, `curl -f` + `jq -e`, image smokes) | Phase 7 |
| 13 | Capability descriptor drifts from interfaces; per-file vs per-type contradiction | Medium | Accept (derive by type assertion, omit when unresolved, per-row actions from Stat) | Phase 5 |
| 14 | Docs phase undersized; coverage guard is one manual grep; error table invented | Medium | Accept (4d, CI route/command/error checks, inventory-derived table) | Phase 6 |
| 15 | Scope additions beyond batches A–F were unlabelled | Medium | Accept (modified: explicit Scope decision section lists them; user approved all) | plan.md |

**Verification:** 16 plan claims spot-checked against code; 4 failed and were corrected (owner DB resolution claim, "older binaries ignore the column", sanitizer rejection, `UniquePath` signature). Whole-plan consistency sweep run after the edits.

## Validation Log

### Session 1 — 2026-12-27

| # | Question | Decision |
|---|----------|----------|
| 1 | Owner fallback when `web.owner_chat_id` is unset | First whitelisted user ordered by `users.id`; logged at boot |
| 2 | `/watch` with the userbot disabled | Refuse and do not persist the watch |
| 3 | Destructive storage routes credential | Require an explicit `web.api_token`; auto-generated token → 403 `not_configured` |
| 4 | Telegram album item delete | Delete only the mapped message id; siblings stay |

### Verification Results
- **Tier:** Full
- **Claims checked:** 16 (red-team fact-check) + 4 validation decisions
- **Verified:** 16 | **Failed:** 0 after plan corrections | **Unverified:** 0

#### Failures resolved during red team
1. [Fact Checker] `settings.OwnerChatID` does not read the DB → owner design replaced with explicit setting + ordered fallback.
2. [Contract Verifier] `SaveWithProgress` has 5 call sites, not 3 → phase 3 updated; `saveOnce` preference fixed.
3. [Flow Tracer] `EnsureForkSchema` cannot repair `TaskRecord` → phase 4 adds per-model repair + convergence check.
4. [Scope Auditor] Schema 4 is unbootable on fork.2 → automatic pre-migration snapshot + phase-7 crash-loop drill.

### Whole-Plan Consistency Sweep
- Files reread: plan.md, phase-01…07
- Decision deltas checked: 7 (owner field, `owner_user_id`, migration numbering, album model, progress/batch signatures, S3 read/list cut, approval gates)
- Reconciled stale references: 6
- Unresolved contradictions: 0
