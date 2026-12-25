---
title: "Phase 9: Post-Cook Review"
status: todo
phase: 9
priority: P1
effort: "8h"
dependencies: [phase-08-docs-and-release]
---

# Phase 9: Post-Cook Review

## Overview

Mandatory adversarial review before reporting the migration done. Four review lenses run in parallel over the fork's delta against the new upstream tree, findings are adjudicated and fixed, a behavior-preserving simplifier pass follows, one focused failure-mode re-review covers the simplifier diff, and the full matrix is rerun. Exit with zero open Critical/High findings and a green matrix.

## Key Insights

- The fork delta to review is `git diff upstream/main..HEAD` (fork features + conflict resolutions). The merged upstream changes are `git diff 9ecb6ca..upstream/main`; review the resolution hunks separately where the fork diverges deliberately (`core/core.go`, `database/migration.go`, `storage/telegram/telegram.go`, `client/bot/handlers/utils/shortcut/tftask.go`).
- Previous protocol (plan `261110-1257`, Phase 11) found 0 Critical / 4 High / 13 Medium across four lenses; use the same lens prompts for comparability.
- The highest-risk new surfaces: web upload (path traversal, staging permissions, auth/CSRF), lifecycle (cancel vs publish race, task record retention), merge-forward (timers, callback data, rule layering), and schema v3 (upgrade/rollback).
- Findings must carry `file:line` evidence; findings without it are rejected without merit evaluation.

## Files to Create / Modify

- Modify: any file with an accepted Critical/High/Medium finding; fixes must be minimal and root-cause based.
- Create: `reports/review-findings.md` (ledger: finding, severity, lens, disposition, commit)
- Create: `reports/phase-09-final-report.md` (matrix + residual risks)

## Tasks & Steps

1. **Freeze the tree.** Ensure Phases 1–8 are committed and the working tree is clean. Record `git rev-parse HEAD` and `git diff --stat upstream/main..HEAD`.
1b. **Verify the 12 red-team findings are applied** before the new review: grep/test `MergeBatch` via `BuildAddSelectStorageKeyboard`, `EnsureForkSchema`, workflow `prerelease`, Phase 1/4/6 ownership, post-`Done` cleanup, `/api/v1/meta`, `web/dist`, `semver.Parse`. A finding that regressed becomes a Phase 9 Critical.
2. **Spawn four reviewers in parallel** (code-reviewer agents), each with:
   - The plan path and the research report.
   - The diff range `git diff upstream/main..HEAD` plus the merge-resolution diff (`git diff 9ecb6ca..upstream/main -- <resolved files>`).
   - A lens prompt and the instruction to cite `path:line` for every finding, cap at 10 findings, and rank by severity.
   - Lenses:
     - **Security Adversary:** upload path traversal/filename sanitization, auth/CSRF/rate limit, staging file permissions, secret leakage, storage path escapes, Telegram topic/ledger manipulation.
     - **Failure Mode Analyst:** cancel/publish race, task record transitions, upload resume with missing staging, relay/cache cleanup, merge-forward timer loss/duplication, watch cursor regressions.
     - **Assumption Destroyer:** upstream behavior assumptions (schema step applied, constructor signatures, `ctx` vs `tctx`, skip sentinel), platform assumptions (Windows paths, Docker temp), dependency API compatibility.
     - **Scope & Complexity Critic:** dead code, duplicate helpers/sentinels, unnecessary divergence from upstream, missing docs/tests, scope creep (watch merge-forward).
3. **Collect and deduplicate** findings; cap at 15; reject any without `path:line` evidence.
4. **Adjudicate** each finding (Accept/Reject) with a rationale; present the accepted set to the user for approval (apply all / review each / reject all). Record dispositions in `reports/review-findings.md`.
5. **Fix** all accepted Critical/High (and accepted Medium where cheap), one commit per logical group with conventional messages. Add regression tests for each behavior fix. Rerun the affected package tests after each commit.
6. **Simplifier pass:** behavior-preserving cleanup of the migration code (deduplicate helpers, align with upstream style, remove dead branches). One commit. No behavior changes.
7. **Focused failure-mode re-review** of the simplifier diff only; fix Critical/High; record any residuals.
8. **Rerun the full matrix** from Phase 6 (`-count=1`), plus the production rehearsal smoke from Phase 7 if the fixes touched migration/lifecycle.
9. **Final report** in `reports/phase-09-final-report.md`: findings by severity, accepted/rejected, fixes, simplifier diff, matrix results, residual risks, and the deferred watch merge-forward note.
10. Report to the user: merge commit, tag, image digests, matrix, residuals. Do not claim done with an open Critical/High.

## Todo

- [ ] Freeze tree; record ranges
- [ ] Verify the 12 red-team fixes are present
- [ ] Spawn 4 lens reviewers
- [ ] Deduplicate + evidence filter
- [ ] Adjudicate + user approval
- [ ] Fix accepted findings + regression tests
- [ ] Simplifier pass
- [ ] Failure-mode re-review of simplifier diff
- [ ] Full matrix rerun
- [ ] Final report
- [ ] Residual risks + deferred watch note

## Verification

```bash
git diff --check
go build ./... && go vet ./...
go test -count=1 ./...
go test -count=1 -tags=sqlite_glebarez ./...
go test -count=1 -tags=e2e ./e2e/...
go test -count=1 -tags=e2e ./e2e/telegram/...
```

- `reports/review-findings.md` has no open Critical/High.
- The simplifier diff is behavior-preserving and re-reviewed.
- The final report links the matrix evidence and the production rehearsal transcript.
- All 12 red-team fixes are present in the final tree and covered by a test or a verification command.

## Risks

- **Review fatigue / false positives:** cap findings and require evidence; reject style-only noise.
- **Late behavior changes:** a Critical fix after Phase 7 invalidates the production rehearsal; rerun the relevant rehearsal checks.
- **Simplifier regressions:** the focused re-review and matrix rerun are mandatory.
- **Red-team fix regression:** a later phase can silently undo the `MergeBatch` copy, `EnsureForkSchema`, or workflow prerelease change; the step 1b gate catches it before review.

## Success Criteria

- Zero open Critical/High findings, including no regression of the 12 red-team fixes.
- Matrix green after the final edit.
- Review ledger + final report exist under the plan's `reports/`.
- The user receives the release artifacts and residual-risk list.
