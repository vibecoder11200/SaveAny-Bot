---
title: "Phase 6: Test Matrix & Windows"
status: todo
phase: 6
priority: P1
effort: "4h"
dependencies: [phase-02-core-lifecycle-and-cleanup, phase-03-merge-forward-integration, phase-04-web-upload-integration, phase-05-upstream-fix-verification]
---

# Phase 6: Test Matrix & Windows

## Overview

Run the full Windows matrix once, after all integration phases, and fix the remaining portability gaps in upstream's new tests. This is the join gate: no matrix run before Phases 2–5 are complete, and no code edits from other phases while it runs.

## Key Insights

- Trial-merge evidence: the matrix is green after normalizing `e2e/task_test.go:77-80` to `filepath.ToSlash` (local storage returns `e2e-upload\uploaded_1.txt` on Windows) and fixing constructor arity in `app/cleanup_test.go:143,203,348`. **Phase 1 already applies the e2e fix; Phase 2 applies the constructor fixes.** Phase 6 only verifies and runs the matrix.
- `TestDirectLinksTask` (`e2e/task_test.go:183-188`) asserts `list.Total == 1`; a failed preceding upload test leaves tasks behind and causes a cascade. Tests must clean up on failure or the suite must isolate task records. Prefer `t.Cleanup` deletion of created tasks.
- The process-signal restart e2e is not supported on Windows (`testenv: not supported by windows`); the previous plan documented this platform limit. It must not fail the suite.
- `go generate ./...` is not byte-idempotent with the committed goreleaser-generated enums: a Go-installed `go-enum` rewrites the header (`Version: v0.9.1`, `Built By: go install`). Revert generated files; do not gate CI on `go generate`.
- The default SQLite driver is ncruces (WASM); `-tags=sqlite_glebarez` selects the alternate. Both must pass. The fork's Windows e2e previously required glebarez; upstream's `964f698` DSN fix should remove that need — verify.
- `go test` caches results; use `-count=1` for the final matrix.

## Files to Create / Modify

- Verify: `e2e/task_test.go` (Phase 1 fix present), `app/cleanup_test.go`, `storage/telegram/upload_limit_test.go` (Phase 2 fixes present), all other test files
- No code changes in this phase unless a failing test exposes a real defect; then fix the root cause, record it, and rerun the affected package plus the matrix.

## Tasks & Steps

1. Verify the forecast fixes are present (do not re-edit Phase 1/2 files):
   - `e2e/task_test.go` compares `filepath.ToSlash(...)` against `e2e-upload/uploaded_1.txt` and deletes created tasks in cleanup.
   - `app/cleanup_test.go` constructors pass `0` as `userID`; `storage/telegram/upload_limit_test.go` expects `ErrSkippedLarge`/`ErrUploadSkipped`.
   - Confirm the signal test is skipped on Windows; if not, this phase owns the gate (`runtime.GOOS == "windows"` + documented message).
2. Revert any `go generate` output (`git checkout -- pkg/enums`), then confirm `go generate ./...` is not part of the gate. Record the header-drift note in the phase/plan.
3. Run the full matrix from a clean tree:
   ```bash
   go build ./...
   go build -tags=no_jsparser,no_playwright ./...
   go build -tags=sqlite_glebarez ./...
   go vet ./...
   go test -count=1 ./...
   go test -count=1 -tags=sqlite_glebarez ./...
   go test -count=1 -tags=e2e ./e2e/...
   go test -count=1 -tags=e2e ./e2e/telegram/...
   ```
4. If a test fails, decide whether it is a portability bug or a real defect:
   - Portability: fix the test only, with a comment.
   - Real defect: fix production code, add a regression test, rerun the affected package plus the matrix.
5. Run the required race check on the touched concurrency surfaces (the lifecycle/queue rewrite warrants it; record the result):
   ```bash
   go test -race ./core/... ./pkg/queue/... ./storage/telegram/...
   ```
6. Capture the matrix results (command, pass/fail, duration) in the plan's Validation Log for Phase 9.

## Todo

- [ ] Verify Windows path + cleanup fixes from Phase 1
- [ ] Verify constructor/skip test fixes from Phase 2
- [ ] Confirm signal test skip on Windows
- [ ] Revert go generate output; document policy
- [ ] Build matrix (3 build variants)
- [ ] Vet
- [ ] Unit tests (both drivers)
- [ ] E2E api + telegram
- [ ] Required race check
- [ ] Record matrix results

## Verification

```bash
go build ./...
go build -tags=no_jsparser,no_playwright ./...
go build -tags=sqlite_glebarez ./...
go vet ./...
go test -count=1 ./...
go test -count=1 -tags=sqlite_glebarez ./...
go test -count=1 -tags=e2e ./e2e/...
go test -count=1 -tags=e2e ./e2e/telegram/...
go test -race ./core/... ./pkg/queue/... ./storage/telegram/...
```

All commands above exit 0. The matrix is run with `-count=1` after the last edit; no cached results.

## Risks

- **Test isolation:** the e2e suite shares a data dir/DB; any aborted test can leak records. Cleanup is the fix; do not disable `Total` assertions.
- **Windows line endings:** `gofmt -l` flags CRLF checkouts; ignore unless a file was written with mixed endings. Use `git diff --check` for real whitespace errors.
- **Race detector** may surface pre-existing fork races; fix only Critical/High and record the rest. It is required here because Phase 2 changes cancel/publish ordering.

## Success Criteria

- All matrix commands pass on Windows with the final tree.
- Test-only portability fixes are commented.
- `go generate` output is not part of the committed change.
- Race check result recorded (pass or documented pre-existing findings).
- Matrix results recorded for Phase 9.
