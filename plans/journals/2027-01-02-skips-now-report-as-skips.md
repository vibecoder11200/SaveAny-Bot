---
title: Skips now report as skips
date: 2027-01-02
summary: "Fixed five misleading skip notifications (single, batch, six task types, task status, watch catch-up) and shipped them as v1.1.0-fork.4 to production."
---

# Skips now report as skips

## What happened

A production log showed `dedup skip (file-id ...): already saved to storage 2` followed by
`Task ... completed successfully`, and the Telegram notification read `✅ Completed`. The audit
behind that observation found five misleading-notification defects; the user chose to fix all
five, then to ship them:

1. Single-file done message rendered the completed wording for a skip. `tfile` now reports a
   skip kind (duplicate vs size policy) through an in-package interface, with new keys
   `single_skipped_duplicate` / `single_skipped_large`.
2. Batch summary ignored execution-time skips: `itemCounts` never looked at
   `ItemPhaseSkipped`, so a batch of dropped files read as a clean completion. The summary now
   adds them to the creation-time skips, in the running line and the final markup.
3. Six task types stored a skip as `completed`: added `core.SkipReporter`
   (`SkippedFiles()`), implemented by aria2dl, directlinks, parsed, telegraph and ytdlp;
   transfer marks skipped elements in `ItemResults` instead.
4. Boot catch-up dropped a peer-less chat with only a log warning. `RunWatchCatchUp` now
   collects those chats per owner and sends one notice naming them and the fix.
5. Task status hid skips entirely: `taskstatus.Skipped` is now a terminal status derived in
   lifecycle from item rows or the reporter, carried by task events, `GET /api/v1/meta` and the
   console.

## Decision

- Skips report as skips and stay distinct from failures: a skipped task fires no success hook,
  keeps the destination path in its record (the file is there), and is terminal but not
  retryable through the failed list.
- Execution-time skips are not failures, so a mixed batch stays `completed` with a skip count in
  the message; only a run that saved nothing becomes `skipped`.
- Regenerating `i18nk/keys.go` surfaced a drift: the generator emits `BotMsgChatidInfoId`
  while the tree used `BotMsgChatidInfoID`. Renamed the call site so `go generate` stays
  reproducible instead of hand-patching the generated file.

## Verification

`go test ./...`, `go test -tags=sqlite_glebarez ./...`, `go vet -tags=e2e ./e2e/...`,
`npx vue-tsc --noEmit` and `scripts/check-docs-coverage.sh` all pass; new tests cover the
single/batch skip wording, the lifecycle status derivation (both paths), the aria2/ytdlp
counters and the bilingual peer notice.

Shipped as `v1.1.0-fork.4` (no schema change) and deployed to production: `/health` reports the
tag, meta reports `schema_version: 5` with `skipped` in the status list, and the first boot
logged the two peer-less chats and sent the new notice.

## Next steps

- Real-message smoke: send a file the account already saved; expect `⏭️ Duplicate skipped` and
  task status `skipped`.
- Run `/watch` → Sync peers for chats -1002688384341 and -1003721580328, then restart.
- Alist storage `Drive Hub Hehe` still points at a missing base path `/3X`.

> Historical work record — not durable authority. Prefer docs/specs/ADRs for current decisions.
