# Ops commands

Fork-added operator commands on the v1 branch. `/status` and `/purge` are
owner-gated, and the owner is resolved on every boot and after every settings
reload, in this order:

1. `web.owner_chat_id` — an explicit designation from the console or the config,
   validated against the whitelist on write and on load.
2. `meta.owner_chat_id` — the value an earlier boot persisted, honored only
   while that account is still whitelisted.
3. The first whitelisted user ordered by `users.id`, persisted to
   `meta.owner_chat_id` so restarts keep the same account.

Each boot logs the acting owner and the source that produced it. Creation order
is a fallback, not a designation: an installation that cares which account owns
the bot sets `web.owner_chat_id`. Until a value resolves, the owner-gated
commands stay closed.

## Database schema

The fork's schema ladder is:

| Version | Contents |
|---------|----------|
| 1 | upstream v1 baseline |
| 2 | fork tables (`saved_file_dedups`, `telegram_saved_files`), fork columns on `users`/`watch_chats`, partial dedup indexes |
| 3 | upstream v1.1.0's `users.merge_forward` (upstream ships it as version 2) |
| 4 | task ownership: `task_records.owner_user_id` and its index |
| 5 | Telegram media-group ledger, the message mapping on `telegram_saved_files`, and the move intents that make a non-atomic copy+delete resumable |

`CurrentSchemaVersion` is 5. A pending migration is preceded by a snapshot of
the live database written next to it (`VACUUM INTO <db>.pre-v<applied>`, mode
`0600`, integrity checked, reused while it stays intact); a snapshot that cannot
be written or verified stops the migration instead of running it without a
rollback path. Self-updates take the same snapshot before replacing the binary
and refuse to proceed when it fails. On boot the server also repairs a database
stamped by stock upstream v1.1.0 (`EnsureForkSchema`): missing fork
tables/columns/indexes are created idempotently before use. `GET /api/v1/meta`
reports `schema_version: 5`.

Web uploads create a visible `upload` task (`/tasks`, web task view) that
stages the body under the temp directory and saves it to the target storage.

## /status (owner only)

Instance health readout. Global statistics would leak deployment details to
every whitelisted account, so the command is gated to the owner, and every
field degrades to `unknown` on error:

- Version and commit, whether the build runs in Docker, uptime, worker count.
- Queue depth: queued and running task counts (queued tasks also show their
  position in `/tasks`, `#N` prefix).
- Watched chat count.
- Cache directory size (single-flight measured, 60 s TTL cache).
- Resume-state size: total `.part`/`.bitmap` sidecar bytes under the cache dir
  (v1's native resume artifacts).
- Database file size.
- Disk free for the cache base and every local storage root, deduped per
  filesystem identity.

## /id [@username | id]

Resolves an entity to the numeric ID that `/save` and `/watch` accept. A bare
`/id` reports the current chat. A numeric argument is validated and normalized
to the Bot API form without a network round trip, and its title is shown only
when the reference is the current chat. A `@username` resolves through the
**userbot** when it is running, so a public channel the bot is not a member of
still resolves, and through the bot context otherwise. The reply states the
title when known, the chat type (channel / group / user / chat) and the numeric
ID.

## /history [page] | search <text> [p<page>] | stats

Reads the caller's saved-file ledger (the `saved_file_dedups` rows described in
[dedup.md](dedup.md)). Every query is scoped to the caller's own account, so the
owner does not see another user's history through it. Pages hold 20 rows, newest
first.

- `/history` — one page of saved files: name, storage, size, save time and,
  when it was recorded, the source chat and message.
- `/history search <text>` — literal substring match over the storage path, the
  storage name and the Telegram file unique ID. LIKE wildcards are escaped, so
  the search matches what was typed. A trailing `p<number>` token sets the page
  (`/history search report p2`), which keeps a query ending in a plain number
  part of the search text.
- `/history stats` — total count and size, a breakdown per storage, and the last
  14 days by day.

The ledger records successful saves: a task that failed, was cancelled, or
skipped its file as already present adds no row.

## /purge <storage name> (owner only)

Clears the bookkeeping of one storage and reports both row counts. Run it after
deleting files by hand outside the bot: the ledgers would otherwise keep
treating the removed content as already saved and block re-saves.

- The **dedup ledger** is cleared for the requesting user's own scope, because
  dedup keys are per user.
- The **Telegram saved-path ledger** is cleared storage-wide. One Telegram
  storage maps to one destination chat and v1 storages are shared by default, so
  this half affects every user of that storage — hence the owner gate rather
  than the whitelist gate.

If the second half fails, the reply reports the rows that were already removed
instead of claiming success. Deleting files through the console or the API does
not need `/purge`: those paths drop their own ledger and dedup rows as part of
the delete.
