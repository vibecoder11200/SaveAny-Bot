# Feature gap audit — v1.1.0-fork.2

Date: 2026-12-27. Method: four read-only audits (bot commands, web API/UI, storage
implementations, fork feature matrix) cross-checked against code, tests and docs.
Every claim cites `path:line`; items marked **[verified]** were re-read directly.

## Corrections to earlier assumptions

- **Storage edit does not erase unknown config keys.** `PUT /storages/{id}` merges
  into the stored JSON (`settings/settings.go:758-772`) and skips `__MASKED__`, so a
  UI save without `topic_id` preserved it. The real defect was that `topic_id` was
  invisible/uneditable in the console, not data loss. Fixed in this batch.
- **Published docs are generated from `docs/content/{en,zh}` only** (`hugo.toml:28,38`);
  `docs/fork/*.md` is not on the docs site, so every fork feature documented only
  there is effectively undocumented for users.

## P0 — security / authorization

| # | Finding | Evidence | Fix |
|---|---------|----------|-----|
| P0-1 | `/update` has **no owner gate**: any whitelisted user can download a binary and restart the process. `/purge` and `/status` already gate on `settings.OwnerChatID` | `client/bot/handlers/update.go:22,102-134` vs `purge.go:30`, `status.go:30` | Gate both handlers on `OwnerChatID` (same message as purge) |
| P0-2 | `/tasks` lists the process-wide queue and lets any whitelisted user cancel/retry anyone's tasks (relevant in shared groups) | `client/bot/handlers/tasks.go:110-185`, `core/core.go:285`, `pkg/queue/task.go:27-32` | Carry the owner `user_id` in `TaskInfo`; filter list/cancel/retry |
| P0-3 | `/parser install` stores and executes arbitrary JS (whitelist-only, but no owner gate) | `client/bot/handlers/parser.go:31-39`, `parsers/js/js.go:200-253` | Restrict install to owner, or document the trust model |
| P0-4 | `/dirs add` and `/rules add` persist unvalidated paths (the traversal checks exist only inside backends, inconsistently) | `dir.go:66`, `rule.go:120` vs `watch.go:135` (sanitized) | Reuse the watch-path sanitizer |
| P0-5 | S3 `region` is unvalidated and optional while SigV4 uses it verbatim; `endpoint` is documented optional but rejected when empty | `config/storage/s3.go:19-35`, `pkg/s3/client.go:117-125`, `storages.md:55` | Validate region; align docs/UI with `Validate` |

## P1 — functional bugs

| # | Finding | Evidence |
|---|---------|----------|
| P1-1 | `/watch` rejects `storage:<name>` when the user has no default storage, contradicting the documented override | `watch.go:55-58`; `docs/fork/watch.md:27-31` |
| P1-2 | `/watch` reports success with no userbot enabled, then never fires (both intake paths are gated) | `watch.go:44-155`, `watch.go:607`, `app/app.go:134` |
| P1-3 | `/id` advertises `[@username \| id]` but requires `@` and rejects numeric IDs; no bot-context fallback | `id.go:19-29` vs `docs/fork/ops.md:39-43` |
| P1-4 | `/purge "My Alist"` is impossible: `strings.Fields` + `len(args) != 2` | `purge.go:24-27` |
| P1-5 | `/rules preset` duplicates every preset on each run (no unique index, no existence check) | `rule.go:150-172`, `database/model.go:104-111` |
| P1-6 | `/history search` matches path **or storage name**, docs promise file id; `escapeLike` backslash rule is identity | `database/saved_file_history.go:45-47,64-68` vs `ops.md:51` |
| P1-7 | `/parser` returns `nil` after help, so the dispatcher continues into later handlers; unknown subcommand is a silent no-op | `parser.go:21-30` |
| P1-8 | `/save` splits on single spaces instead of the quote-aware splitter used by `/watch`, `/transfer`, `/rules` | `save.go:31,66` |
| P1-9 | `/status` walks the cache tree twice per call; a DB error renders watch count 0 with only a log line | `status.go:48-66` |
| P1-10 | Storage "Test" false-negatives on fresh destinations: S3 (`Exists("")` 404), WebDAV, Rclone, Alist; only Telegram implements `StorageTester` | `settings/settings.go:837-849`, `storage/s3/s3.go:101-109`, `webdav/client.go:222-233`, `rclone.go:179-197`, `alist.go:399-430` |
| P1-11 | Only `local` implements `StoragePathSaver`; alist/webdav/s3 rename on conflict inside `Save` without returning the real path → metadata sidecar written beside the requested name | `storage/storage.go:93,125`, `core/tasks/tfile/execute.go:140,187` |
| P1-12 | `Telegram.Exists` returns `(false, nil)` without work when the storage ID cannot be resolved (fail-open), and only consults its ledger | `storage/telegram/telegram.go:99-118` |
| P1-13 | Telegram has no path-conflict handling at all: same-name saves duplicate messages, unlike every other backend | `telegram.go:184-190,225+` |
| P1-14 | Rclone `OpenFile` can return a 0-byte reader with nil error (empty `lsjson`) | `storage/rclone/rclone.go:270-291` |
| P1-15 | S3/WebDAV need `Content-Length` for PUTs but do not declare `CannotStream`, so stream mode sends size −1 / omits length | `storage/storage.go` (only alist/telegram declare), `core/tasks/tfile/stream.go:17-30`, `pkg/s3/client.go:196-210` |
| P1-16 | Alist conflict path bypasses `JoinStoragePath`, producing relative `File-Path`/mkdir when `base_path` lacks `/` | `storage/alist/alist.go:132-141,199-232` |
| P1-17 | `Reload` retires storage instances without closing them → one leaked Alist token-refresh goroutine per reload | `storage/load.go:168-177`, `storage/alist/alist.go:100-118` |
| P1-18 | No backend implements Delete/Copy/Move/Stat, and there is no `ErrNotSupported`, so capability gaps are invisible to API/UI | `storage/storage.go:22-31` |

## P2 — docs, UI, tests

- **API docs**: 63 routes, 13 documented. All of auth, storage writes, users/dirs/rules/watches, telegram bot/userbot/workers, parsers, filesystem and `system/update` are undocumented (`api/router.go:35-103` vs `docs/content/en/usage/api.md`).
- **Bot commands**: `/purge`, `/history`, `/status`, `/id` exist but are absent from the published site and from the in-bot `/start` help (`register.go:37-40`, `client/bot/assets/i18n/en.yaml:31-38`, `hugo.toml:28,38`).
- **Doc vs code mismatches**: dedup "blocked before download" (hash layer needs the download); `/history` search fields; `GET /api/v1/update` vs `/system/update`; `deployment/migration.md` says v0 is not migrated while the fork auto-imports; importer cursor-collision and `--config` claims; catch-up "once per process start" vs nil-userbot skip; `/purge` scope wording; owner "captured at first boot" vs lazy capture; catch-up boot-wide caps undocumented; `/history` does not read the Telegram ledger.
- **UI**: `rate_limit` hint stated requests/second while the code uses seconds between sends (fixed in this batch); `rate_burst` hint; Alist "token or credentials" rule and WebDAV required credentials not enforced by the form; `enable` undocumented.
- **Missing tests**: `/purge`, `/history`, `/status`, `/id`, `/save` batch grammar, `/transfer`, `/update` apply, `/tasks` scoping, resend delivery, userbot login/session, owner capture, `tfile` SkipLarge mapping, watch filters/albums end-to-end, `/users` unit, `applyUpdate`.
- **No `tgbatch` anywhere** (command/task/doc/test). The batch capability is `/save <chat> <start>-<end>`; if `tgbatch` is expected from v0, it was never ported.
- **Watch merge-forward batching remains deferred by design** and documented as such (`docs/fork/watch.md:7-10`); no test asserts the watch path ignores it.

## Fix batches (recommended order)

| Batch | Contents | Risk |
|-------|----------|------|
| A | P0-1 (`/update` owner gate), P0-4 (path sanitizing) | Low; authorization narrows |
| B | P1-1, P1-3, P1-4, P1-6, P1-7, P1-9 (small logic fixes + tests) | Low |
| C | P1-10 (storage Test) and P1-11 (real path) | Medium; touches `settings` and storage contracts |
| D | P2 docs: fork commands in the site/help, API reference, doc-vs-code corrections | Low |
| E | P0-2 (per-user task scoping) | Medium; changes the queue contract |
| F | Storage capability matrix (Delete/Copy/Move/Stat, `ErrNotSupported`) | High; new feature surface |
