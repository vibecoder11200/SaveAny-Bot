---
title: "Operations Commands"
weight: 40
---

# Operations commands

Four commands cover the day-to-day work of running the bot: finding out what it
has saved, what state it is in, which chat an ID refers to, and resetting the
bookkeeping after files were removed by hand. All four are read-only except
`/purge`, and `/purge` and `/status` are limited to the instance owner.

## /history

`/history` lists what you saved and when, newest first.

```text
/history                     # first page
/history 2                   # page 2
/history search report       # search the filenames
/history search report p2    # page 2 of a search
/history stats               # totals, per storage, last 14 days
```

Each row shows the file name, the storage it was saved to, its size, the time it
was saved and, when the source is known, the chat and message it came from.
The ledger is per user: every query is scoped to your own account, and the owner
does not see another user's history through it.

Two things are worth knowing about the contents:

- The history records successful saves. A task that failed, was cancelled, or
  skipped a file as already present does not add a row.
- `/purge` clears the history of one storage, so rows disappear together with
  the ledger that prevented re-saving the same content.

`/history stats` summarises the same ledger: the total count and size, a
breakdown per storage, and the last 14 days by day.

## /status

`/status` reports the running instance. It is limited to the owner configured in
**Settings → Web → Owner chat ID** (`web.owner_chat_id`); without an owner the
command refuses.

```text
/status
```

The report contains the version and commit, whether the process runs in Docker,
uptime, the number of bot workers, the queue depth (queued and running tasks),
the number of watched chats, the size of the download cache and the resume
state, the size of the database, and the free space of each local storage root.

It reads the live process state, so it answers "is it busy right now" rather
than "what happened today"; use `/history` for the latter.

## /id

`/id` resolves a chat reference to the numeric ID that `/save` and `/watch`
accept.

```text
/id                  # the current chat
/id @acherkrau       # a public channel by username
/id -1001234567890   # an id, echoed with its title and type
```

The userbot is used when it is running, so a public channel the bot is not a
member of still resolves. Without the userbot, only chats the bot can already
see resolve. The reply states the title, the chat type and the numeric ID.

## /purge

`/purge` resets the bookkeeping of one storage. Run it after clearing a chat by
hand: the bot would otherwise still believe the content is already saved and
skip it.

```text
/purge my-storage
```

What it clears, and for whom:

- The **saved-file ledger** of that storage (the Telegram message mapping) is
  storage-wide. One Telegram storage maps to one destination chat, and v1
  storages are shared by default, so this half affects every user of that
  storage.
- The **dedup ledger** is cleared for the requesting user's own scope, because
  dedup keys are per user.

Because one half is storage-wide, `/purge` is limited to the owner. If the
second half fails, the reply reports the rows that were already removed instead
of claiming success.

Deleting files through the console or the API does not need `/purge`: those
paths drop their own ledger and dedup rows as part of the delete.
