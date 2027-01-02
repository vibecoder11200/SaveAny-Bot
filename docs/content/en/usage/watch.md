---
title: "Watch Chats"
weight: 4
---

# Watch Chats

{{< hint warning >}}
This feature requires enabling UserBot integration.
{{< /hint >}}

You can watch messages in a specific chat and automatically save them to the default storage, following storage rules. You can also add filters so that only matching messages are saved.

Send `/watch` to manage watched chats:

- **Add watch** — shows the syntax for adding a chat
- **Watched chats** — lists watched chats and lets you stop each one
- **Notifications** — toggles task notifications for all watched chats
- **Sync peers** — imports the Userbot dialog list into the peer cache

To start watching a chat, send:

```text
/watch <chat_id/username> [storage:<name>] [dir:<path>] [msgre:<regex>] [mediatype:<types>]
```

To stop watching, open **Watched chats** from `/watch` and select the chat.

## Flags

The chat argument is positional. The flags are optional, and they can appear in any order after it:

```text
/watch -1002229835658 storage:archive dir:photos mediatype:photo,video msgre:.*hello.*
```

| Flag | Meaning |
|---|---|
| `storage:<name>` | Destination storage by name. It is resolved to its stable ID when the watch is created, so renaming the storage does not orphan the watch. |
| `dir:<path>` | Directory inside the destination storage. It is cleaned when the watch is created and again at save time. |
| `msgre:<regex>` | Go regular expression matched against the caption and the file name. It may contain spaces and colons and ends at the next flag. At most 512 characters. |
| `mediatype:<types>` | Comma-separated media types to keep: `photo`, `video`, `animation`, `audio`, `voice`, `sticker`, `document`, plus the aliases `gif`, `music`, `vid`, `img` and `doc`. An unknown type is rejected. |

An override replaces the rule layer for that watch: `storage:` alone targets the storage root, and `dir:` alone keeps the default storage. Without an override, storage rules and user defaults apply as before.

The instance-wide allowed media types are never bypassed. A per-watch `mediatype:` replaces your per-user default for that watch rather than being combined with it.

## msgre

Regex-match the message text. For example:

```text
/watch -1002229835658 msgre:.*hello.*
```

This will watch the channel with ID `-1002229835658`, and only save messages whose text contains `hello`. Use the Bot API form: positive IDs for users, negative IDs for basic groups, and `-100...` for supergroups and channels.

## Catch-up after restart

When the instance starts, watches backfill what their chats delivered while it was down. The first start of a watch records the newest message as its cursor and backfills nothing; after that, history is fetched upward from the cursor:

- At most 500 messages per watch per start, in pages of 100 with a one-second pause between requests, within a 10-minute budget for that watch.
- At most 500 resolved files and 30 minutes across all watches per start. Watches that were not reached keep their cursor and are served on the next start.
- A message is enqueued at most once: anything at or below the cursor is skipped, and the cursor only advances after a durable enqueue.

The catch-up needs the Userbot enabled, because the Userbot fetches history. It runs once per process start, not on every settings save.

## Task notifications

Task notifications are disabled by default for every user. Enable them with `/watch` → **Notifications** to get a message for every message the bot picks up from a watched chat, updated with the download progress and the final result. Disable them the same way.

Notifications are sent by the bot to your private chat with it. The toggle is per user, not per watched chat.
