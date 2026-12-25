# Merge forwards (interactive batching)

Per-user mode that turns a burst of forwarded/sent media into one batch saved
into one new subdirectory. Added by upstream v1.1.0 and kept by the fork.

## Enabling

- Bot: `/config` → **Merge forwards** (toggles `users.merge_forward`).
- Web console: **Users** page → edit user → **Merge forwards** checkbox
  (`PATCH`/`PUT /api/v1/users/{id}` with `"merge_forward": true`).
- API: `merge_forward` is returned by `GET /api/v1/users` and accepted by
  `PUT /api/v1/users/{id}` alongside `media_filter`.

Default off. Existing users keep the column's zero value; schema v3 adds it.

## Window semantics

While enabled, every supported media message the user sends within
`telegram.media_group_timeout` seconds joins one synthetic batch
(`groupID = 0`), even when Telegram delivers the photos and videos as separate
messages or with different `GroupedID`s.

- **More than one file**: one task with N items under a single new
  subdirectory named after the first file. With rules enabled, the whole batch
  is treated as an album for matching, so
  `IS-ALBUM true <storage> NEW-FOR-ALBUM` routes all files to the rule's
  storage and one new directory.
- **Exactly one file**: plain single-file save, no extra subdirectory.
- **Timer reset**: every new message in the window restarts the timer; the
  batch flushes at the timeout.
- **Storage picker**: when no storage is bound to the chat (`storage.FromContext`
  is empty), the merged flag travels in the callback data and survives the
  storage selection and conflict-strategy prompts.

## Fork behavior preserved inside a batch

- Creation-time dedup pre-check: files already in the user's
  `saved_file_dedups` ledger for the resolved storage are dropped before the
  task exists and listed as skipped.
- `SkipLarge`: an oversize item is marked skipped, never failed, and writes no
  ledger/dedup row.
- Album captions (`ApplyAlbumCaptions`), conflict strategies
  (rename/ask/overwrite/skip) and per-item `user.ID` threading work as in a
  normal batch.

## Watch is not affected

`/watch` batching is deliberately unchanged: watched chats still save each
Telegram album per its own `GroupedID`, with the fork's cursor and catch-up
semantics. Merge-forward is an interactive-only feature; making the watch path
aggregate across messages is deferred (see [watch.md](./watch.md)).

## Storage-picker regression note

`msgelem.BuildAddSelectStorageKeyboard` originally rebuilt the cached
`tcbdata.Add` without `MergeBatch`, silently downgrading a merged batch after
the user picked a storage. The fork copies the flag and a test asserts it
survives the keyboard round trip.
