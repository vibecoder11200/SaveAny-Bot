# Content dedup (3 layers)

The fork deduplicates saves per user across three layers, checked in order — the
first hit skips the work of the layers below it. Only the first layer can decide
before any I/O: the hash layer needs the downloaded bytes, and the Telegram
ledger needs a resolved destination path.

## Layer 1 — Telegram file ID

Checked when the task is created, before anything is downloaded. Telegram
assigns a stable file ID to identical media; a hit means the exact file was
already saved by this user to this storage. Zero network I/O to decide, and a
skip here saves both the download and the upload.

## Layer 2 — Content hash

Checked once the bytes exist and before the upload: the sha256 of the downloaded
cache file compared against hashes this user already recorded for the storage.
It catches identical content that arrived under a different file ID, so it
survives renames and re-uploads. A hit skips the upload; the download has
already happened.

## Layer 3 — Re-save ledger (telegram saved paths)

For telegram storage: a ledger of every path this bot has saved through that
storage, consulted when the destination path is resolved. Telegram offers no way
to ask whether a file already exists in a chat, so conflict detection and
skip-on-recovery ride on this ledger. Files placed into the chat by hand are
invisible to it.

## Semantics

- **Scoping**: every layer is scoped per (user, storage). Users never see
  each other's saves; the same content on another storage re-saves.
- **Fail-open**: a ledger error never blocks a save — the worst case is a
  duplicate, not a lost file.
- **API-created tasks carry no user context** (`userID = 0`): dedup is
  disabled for them by design, so the web API cannot be poisoned by or poison
  user-scoped ledger rows. This includes web uploads (`POST /api/v1/uploads`):
  no `saved_file_dedups` row is written; only the storage's own bookkeeping
  (e.g. the Telegram saved-path ledger) records the save.
- **Recording is idempotent** against partial unique indexes; a resend
  (file re-referenced without moving bytes) records an empty hash — the bytes
  never touched this disk.
- **Overwrite disables creation-time checks**: choosing overwrite means the
  user asked to replace, so dedup does not second-guess it.
- **A skip is reported as a skip**: the single-file notification names the
  duplicate and the path it already lives at, a batch summary counts skipped
  files apart from saved ones (including skips decided while the batch runs),
  and a task whose every file was skipped ends with the `skipped` status
  instead of `completed`.
- Watch tasks run the same layers, except that the `skip` conflict strategy
  asks the backend instead of the user: `Storage.Exists` on the destination
  path drops the file from the batch, silent because a watched chat has no
  prompt to answer.

## Inspecting and clearing

- `/history` lists the rows the caller's own saves recorded (see
  [ops.md](ops.md)); `/history stats` aggregates them.
- `/purge <storage>` clears the caller's dedup rows for that storage together
  with the storage-wide Telegram saved-path ledger — run it after deleting
  files by hand outside the bot.
