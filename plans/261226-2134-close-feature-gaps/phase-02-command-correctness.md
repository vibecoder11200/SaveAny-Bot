---
phase: 2
title: "Command Correctness"
status: pending
priority: P1
effort: "3d"
dependencies: [1]
---

# Phase 2: Command Correctness (batch B + P1-2/P1-5/P1-8)

## Goal

Fix every command-level defect found by the audit so documented behavior matches reality, with a regression test per fix.

## Context & evidence

| Defect | Evidence |
|---|---|
| `/watch` requires a default storage even with `storage:` override | `client/bot/handlers/watch.go:50-58` |
| `/watch` reports success with the userbot disabled | `watch.go:44-155`, `watch.go:607`, `app/app.go:127,200` |
| `/id` requires `@` and rejects numeric IDs; no chat fallback | `id.go:19-29` vs `docs/fork/ops.md:39-43` |
| `/purge` cannot accept a quoted storage name | `purge.go:24-27` |
| `/history search` ignores file ids; `escapeLike` leaves `\` unescaped | `database/saved_file_history.go:43-47,66-68` |
| `/parser` returns `nil` after help; unknown subcommand silent | `parser.go:16-30` |
| `/save` splits on plain spaces | `save.go:31,66` vs `strutil.ParseArgsRespectQuotes` (`watch.go:46`) |
| `/status` walks the cache twice; DB error renders 0 | `status.go:48-66,113-150` |
| `/rules preset` duplicates every preset per run | `rule.go:150-172`, `database/rule.go:5` |
| `/dirs add` duplicate reports a generic failure | `dir.go:63-67` |
| `/tasks` failed+partial truncation starves `partial` rows | `tasks.go:186-201` |
| `/transfer` silently drops vanished files | `transfer.go:211-215,231-238` |
| `/download` hides cache-write errors | `download.go:100-102` |

## Files to Create / Modify

- Modify: `client/bot/handlers/{watch.go,id.go,purge.go,parser.go,save.go,status.go,rule.go,dir.go,tasks.go,transfer.go,download.go}`
- Modify: `database/saved_file_history.go`, `database/rule.go`, `common/utils/fsutil/dirsize.go`, `common/utils/strutil/string.go`
- Modify: `common/i18n/locale/{en,zh-Hans}.yaml`
- Tests: `client/bot/handlers/{watch_args_test.go,id_test.go,purge_test.go,history_test.go,parser_test.go,save_args_test.go,tasks_test.go,rules_test.go,dir_test.go}`, `database/saved_file_history_test.go`, `common/utils/strutil/string_test.go`

## Tasks & Steps

1. `/watch`: parse args first; require `user.DefaultStorageID` only when no `storage:` override; when `config.C().Telegram.Userbot.Enable` is false, reply a specific error and do not persist.
2. `/id`: use `tgutil.ParseChatID` (`common/utils/tgutil/resolve.go:15-66`) for `@username` and numeric IDs; no argument resolves the current chat; answer with id, title/username and type.
3. `/purge`: `ParseArgsRespectQuotes`, exactly one storage argument, keep the owner gate.
4. `/history`: include `file_unique_id` in the predicate; escape `\` as `\\` (keep `ESCAPE '\'`); tests for wildcard and backslash literals.
5. `/parser`: return `dispatcher.EndGroups` after help and on unknown subcommands (show help).
6. `/save`: `ParseArgsRespectQuotes` for single and batch paths; keep the documented grammar.
7. `/status`: one walk returning total + resume-sidecar bytes (extend `fsutil`), and return the DB error instead of rendering 0.
8. `/rules preset`: skip presets already present for the user (type + name); report imported/skipped. Apply phase 1's traversal rejection to the preset base path.
9. `/dirs add`: map the unique violation to "directory already exists"; use phase 1's reject-on-traversal.
10. `/tasks`: merge failed+partial, sort by created desc, then take the limit.
11. `/transfer`: report the count of files that vanished between listing and confirm; `/download`: surface cache-write errors with a user-facing message.
12. Add en/zh-Hans keys for every new message; keep existing keys stable.

## Verification

```bash
gofmt -l client database common
go build ./... && go vet ./...
go test -count=1 ./client/bot/handlers/... ./database/... ./common/utils/...
```

## Acceptance Criteria

- [x] `/watch -100… storage:Name` succeeds without a default storage; disabled userbot is refused with no watch persisted.
- [x] `/id 123456789`, `/id @name` and bare `/id` all resolve.
- [x] `/purge "My Storage"` and `/purge MyStorage` work; owner gate unchanged.
- [x] `/history search` matches file-id prefixes and literal backslashes.
- [x] `/parser` help/unknown end the dispatcher chain.
- [x] Quoted `/save` arguments parse; existing grammar unchanged.
- [x] `/status` performs one cache walk and reports DB failures.
- [x] `/rules preset` is idempotent; `/dirs add` reports duplicates specifically and rejects traversal.
- [x] `/tasks` shows both failed and partial rows up to the limit.
- [x] Each fix has a test that fails on the pre-fix behavior.

## Risks & Rollback

- `/watch` now refuses without a userbot (intentional). `/rules preset` skips duplicates (previously multiplied).
- Rollback: revert the phase commit; no schema change.
<!-- Updated: Validation Session 1 — decisions confirmed by red team and validation -->
