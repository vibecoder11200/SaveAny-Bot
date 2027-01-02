---
title: "HTTP API"
weight: 20
---

# HTTP API

SaveAny-Bot provides an HTTP API that allows you to programmatically create download/transfer tasks, query task status, cancel tasks, and more — without going through Telegram.

## Enabling the API

The API shares the web console listener and port; there is nothing separate to enable. The web console listens on `127.0.0.1:28080` by default. Set an access token under **Settings → Web**:

- `Access token`: used for direct Web UI access through `/?token=...` and with `Authorization: Bearer <token>` for the API.
- `Web listen address`: shared by the console and API; use `0.0.0.0:28080` when it must be reachable from other hosts.

All endpoints live under `/api/v1`.

## Authentication

Set an access token under **Settings → Web**, then send it in the request header:

```
Authorization: Bearer <your-token>
```

If no access token is configured, a random token is generated on every start and printed in the log as part of the direct Web UI URL. That value also works as a Bearer token for the current process.

You can also use the web console login cookie. Non-GET requests made with a cookie also require the `X-CSRF-Token` header.

Authentication failures return `401`:

```json
{ "error": "unauthorized", "message": "authentication required" }
```

## Error Response Format

All errors use a consistent JSON format:

```json
{
  "error":   "error_code",
  "message": "human readable description"
}
```

Common error codes:

| Error Code | HTTP Status | Meaning |
|---|---|---|
| `unauthorized` | 401 | Authentication failed |
| `invalid_request` | 400 | Malformed request body or parameters |
| `task_creation_failed` | 400 | Failed to create task |
| `task_not_found` | 404 | Task ID does not exist |
| `cancel_failed` | 500 | Failed to cancel task |
| `internal_error` | 500 | Internal server error |

---

## Endpoints

### GET /health — Health Check

No authentication required.

**Response `200 OK`:**

```json
{ "status": "ok", "version": "1.0.0" }
```

---

### GET /api/v1/storages — List Storages

Returns all currently loaded storage backends.

**Response `200 OK`:**

```json
{
  "storages": [
    {
      "storage_id": 1,
      "name": "local",
      "type": "local",
      "enable": true,
      "config": { "base_path": "/app/downloads" },
      "config_version": 1
    }
  ]
}
```

---

### Storage files

These routes browse and change the files a storage holds. They are the only
destructive storage surface, and they refuse to run unless `web.api_token` is
configured: answering `403 not_configured` rather than falling back to the
process token keeps a stray call from being indistinguishable from an operator
action. Every accepted call is audit-logged with the credential kind, the
storage, the paths and the outcome.

`capabilities` is derived from the live backend, not from a static list, so a
storage that failed to initialize is absent from the listing entirely and each
row carries only the actions it supports.

| Route | Purpose |
|---|---|
| `GET /api/v1/storages/{id}/files?path=&limit=&offset=` | List a directory; `total` supports paging |
| `GET /api/v1/storages/{id}/files/stat?path=` | Describe one path |
| `DELETE /api/v1/storages/{id}/files?path=` | Remove one file |
| `POST /api/v1/storages/{id}/files/copy` | Copy `source_path` to `target_path` |
| `POST /api/v1/storages/{id}/files/move` | Move `source_path` to `target_path` |

Copy and move take `{"source_path": "...", "target_path": "...", "overwrite": false}`.
They never invent a name: an occupied target answers `409 target_exists` unless
`overwrite` asks for the replacement. Errors map as `400 invalid_path`
(directories, escaping paths), `404 file_not_found`, `409 target_exists`,
`501 not_supported` (a backend without the operation, or a Telegram ledger row
whose message id was never recorded) and `502 storage_operation_failed`.

```json
{
  "storage_id": 1,
  "storage_name": "local",
  "path": "downloads",
  "entries": [
    {
      "name": "report.pdf",
      "path": "downloads/report.pdf",
      "size": 4096,
      "is_dir": false,
      "mod_time": "2027-01-02T10:00:00Z",
      "can_delete": true,
      "can_copy": true,
      "can_move": true
    }
  ],
  "total": 1,
  "limit": 100,
  "offset": 0,
  "capabilities": {
    "stat": true,
    "delete": true,
    "copy": true,
    "move": true,
    "recursive_delete": false,
    "list": true,
    "read": true
  }
}
```

---

### GET /api/v1/meta — API and Capability Metadata

Returns the frozen v1 capability vocabulary and the database schema version the
running build expects (currently `5`: fork dedup/watch, then upstream's
`merge_forward` renumbered, then task ownership, then the Telegram ledger and
move intents).

```json
{
  "api_version": "v1",
  "version": "1.0.0",
  "schema_version": 5,
  "chat_id_format": "bot_api",
  "task_types": ["tgfiles", "tphpics", "parseditem", "directlinks", "aria2", "ytdlp", "transfer", "upload"],
  "task_statuses": ["queued", "running", "completed", "partial", "failed", "cancelled"],
  "task_item_statuses": ["completed", "failed", "skipped", "cancelled"],
  "storage_types": ["local", "webdav", "alist", "telegram", "s3", "rclone"],
  "rule_types": ["FILENAME-REGEX", "MESSAGE-REGEX", "IS-ALBUM"],
  "filename_strategies": ["default", "message", "template"],
  "conflict_strategies": ["rename", "ask", "overwrite", "skip"]
}
```

Chat IDs use the Bot API form: positive IDs for users, negative IDs for basic groups, and `-100...` IDs for supergroups and channels.

---

### GET /api/v1/task-types — List Supported Task Types

**Response `200 OK`:**

```json
{
  "types": [
    { "type": "directlinks", "label": "directlinks" },
    { "type": "tgfiles", "label": "tgfiles" }
  ]
}
```

The `upload` type is created through `POST /api/v1/uploads`, not `POST /api/v1/tasks`.

---

### GET /api/v1/media-metadata — Media Metadata Lookup

Inspect a Telegram message link, direct media URL, or other yt-dlp-supported media URL and return available metadata without downloading the full file.

Request:

```bash
curl -X GET "http://127.0.0.1:28080/api/v1/media-metadata?url=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Dxxx" \
  -H "Authorization: Bearer YOUR_TOKEN"
```

Response:

```json
{
  "url": "https://www.youtube.com/watch?v=xxx",
  "title": "Example title",
  "thumbnail": "https://example.com/thumb.jpg",
  "uploader": "Example uploader",
  "duration_seconds": 213.0
}
```

Returns `400 invalid_request` when `url` is missing, or `400 metadata_extraction_failed` when Telegram, direct probing, and yt-dlp all fail to inspect the media URL.

---

### POST /api/v1/tasks — Create Task

**Request headers:**

```
Content-Type: application/json
Authorization: Bearer <token>
```

**Request body:**

```json
{
  "type":    "<task_type>",
  "storage_id": 1,
  "path":    "<subpath>",
  "webhook": "<callback_url>",
  "params":  { }
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `type` | string | Yes | Task type — see below |
| `storage_id` | uint | Yes | Target storage ID |
| `path` | string | No | Subdirectory path within the storage |
| `webhook` | string | No | Callback URL invoked when the task reaches a terminal state |
| `params` | object | Yes | Type-specific parameters — see below |

**Response `201 Created`:**

```json
{
  "task_id":      "abc123xyz",
  "type":         "directlinks",
  "status":       "queued",
  "storage_id":   1,
  "storage_name": "local",
  "created_at": "2026-03-11T10:00:00Z"
}
```

#### Task Types and params

##### directlinks — Direct URL Download

Download one or more files from direct HTTP/HTTPS URLs.

```json
{
  "type":    "directlinks",
  "storage_id": 1,
  "path":    "downloads",
  "params": {
    "urls": [
      "https://example.com/file.zip",
      "https://example.com/other.zip"
    ]
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `urls` | []string | Yes | List of download URLs, at least 1 |

##### ytdlp — yt-dlp Media Download

{{< hint warning >}}
Requires yt-dlp to be installed on the system.
{{< /hint >}}

Download videos or audio via yt-dlp, supporting YouTube, Bilibili, and 1000+ other sites.

```json
{
  "type":    "ytdlp",
  "storage_id": 1,
  "path":    "videos",
  "params": {
    "urls":  ["https://www.youtube.com/watch?v=xxx"],
    "flags": ["--extract-audio", "--audio-format", "mp3"]
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `urls` | []string | Yes | List of media URLs, at least 1 |
| `flags` | []string | No | Extra yt-dlp command-line flags; `-o/--output` only contributes its file name template (the download directory is managed by the bot) |

##### aria2 — Aria2 Download

{{< hint warning >}}
Requires Aria2 to be enabled and configured (RPC) under **Settings → Aria2**.
{{< /hint >}}

Download files via the Aria2 download manager, supporting HTTP/HTTPS, FTP, BitTorrent (magnet links, torrent files), and more.

```json
{
  "type":    "aria2",
  "storage_id": 1,
  "path":    "downloads",
  "params": {
    "urls":    ["magnet:?xt=urn:btih:..."],
    "options": { "split": "4" }
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `urls` | []string | Yes | List of download URIs, at least 1 |
| `options` | map[string]string | No | Aria2 download options |

##### parseditem — Parser Plugin Download

Hand a URL off to a registered JS plugin or built-in parser for processing and downloading.

```json
{
  "type":    "parseditem",
  "storage_id": 1,
  "path":    "parsed",
  "params": {
    "url": "https://some-site.com/page"
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `url` | string | Yes | The URL to parse |

Returns `400 task_creation_failed` if no parser is able to handle the URL.

##### tgfiles — Telegram Message File Download

Download files from Telegram messages via message links. Supported link formats:

- `https://t.me/username/123` — public channel or group
- `https://t.me/c/123456789/123` — private channel by numeric ID
- `https://t.me/c/123456789/111/456` — topic message (thread ID / message ID)
- `https://t.me/username/111/456` — topic under a username-based chat

If the message is part of a media group (album), all files in the group are downloaded by default. Append `?single` to the link to force downloading only the single specified message.

```json
{
  "type":    "tgfiles",
  "storage_id": 1,
  "path":    "telegram",
  "params": {
    "message_links": [
      "https://t.me/username/123",
      "https://t.me/c/1234567890/456"
    ]
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `message_links` | []string | No | List of Telegram message links; required unless `chat_id` and `message_range` are used |
| `chat_id` | string | No | Bot API chat ID or username used with `message_range` |
| `message_range` | string | No | Inclusive message range, for example `100-120` |
| `filter` | string | No | Optional regular expression matching message text or file names |

##### tphpics — Telegraph Article Images

Download all images from a Telegra.ph article.

Supported URL prefixes: `https://telegra.ph/`, `http://telegra.ph/`, `https://telegraph.co/`, `http://telegraph.co/`

```json
{
  "type":    "tphpics",
  "storage_id": 1,
  "path":    "telegraph",
  "params": {
    "telegraph_url": "https://telegra.ph/Some-Article-01-01"
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `telegraph_url` | string | Yes | URL of the Telegra.ph article |

##### transfer — Storage-to-Storage Transfer

Transfer files directly between two storage backends without going through Telegram. The source storage must support both listing and reading.

{{< hint info >}}
For `transfer` tasks, the top-level `storage_id` field is still required for validation, but the actual storages used are determined by `source_storage_id` and `target_storage_id` inside `params`.
{{< /hint >}}

```json
{
  "type":    "transfer",
  "storage_id": 1,
  "params": {
    "source_storage_id": 2,
    "source_path":       "backups/",
    "target_storage_id": 1,
    "target_path":       "restored/"
  }
}
```

| params field | Type | Required | Description |
|---|---|---|---|
| `source_storage_id` | uint | Yes | Source storage ID |
| `source_path` | string | Yes | Path within the source storage; must contain at least one file |
| `target_storage_id` | uint | Yes | Target storage ID |
| `target_path` | string | Yes | Destination path within the target storage |

---

### POST /api/v1/uploads — Upload a Local File

Uploads raw file bytes to the server, creates an `upload` task, and then writes the staged file to any configured storage backend asynchronously. Telegram, local, WebDAV, Alist, S3, and rclone targets use the same endpoint.

**Request headers:**

```
Content-Type: application/octet-stream
Authorization: Bearer <token>
```

The optional `X-Webhook-URL` header sets the completion or failure callback.

**Query parameters:**

| Field | Type | Required | Description |
|---|---|---|---|
| `storage_id` | uint | Yes | Target storage ID |
| `filename` | string | Yes | Destination file name; reduced to one safe path component |
| `path` | string | No | Destination directory within the storage |
| `overwrite` | bool | No | Overwrite an existing file; defaults to `false` |

The request body is the file itself, not base64 or JSON:

```bash
curl -X POST "http://127.0.0.1:28080/api/v1/uploads?storage_id=1&path=uploads&filename=movie.mkv" \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/octet-stream" \
  --data-binary @movie.mkv
```

Cookie-authenticated console requests must also send `X-CSRF-Token`.

**Response `201 Created`:**

```json
{
  "task_id": "abc123xyz",
  "type": "upload",
  "status": "queued",
  "storage_id": 1,
  "storage_name": "local",
  "created_at": "2026-11-26T10:00:00Z"
}
```

The task is created only after the full file is staged on the server. Exceeding `web.max_upload_size_mb` returns `413 upload_too_large`; insufficient staging disk space returns `507 insufficient_storage`. The server aborts reads that stall for 30 seconds (`408 upload_timeout`). An interrupted request must be retried from the beginning.

The completed task reports the final destination when the backend renames the file to avoid a conflict. If Telegram skips a file because of `skip_large`, the task fails instead of reporting completion.

---

### GET /api/v1/tasks — List All Tasks

Returns tasks newest first (by creation time). Task records and their creation parameters are persisted in SQLite; queued and interrupted tasks are resumed after a restart. Terminal records remain until deleted through the API.

**Query parameters:** `status`, `type`, `limit`, `offset`, and `owner_user_id`. `owner_user_id` matches the requester's internal user id; omit it to list every owner, pass `0` to list only ownerless tasks (created through this API or by a version that did not record owners). It is a view filter, not an authorization boundary: cancel, retry, and delete stay admin-wide. Each task carries its `owner_user_id` in the response.

**Response `200 OK`:**

```json
{
  "tasks": [
    {
      "task_id":    "abc123xyz",
      "type":       "directlinks",
      "status":     "running",
      "title":      "file.zip",
      "owner_user_id": 1,
      "storage_id":   1,
      "storage_name": "local",
      "path":       "downloads",
      "error":      "",
      "created_at": "2026-03-11T10:00:00Z",
      "updated_at": "2026-03-11T10:00:05Z",
      "progress": {
        "total_bytes":      10485760,
        "downloaded_bytes": 5242880,
        "total_files":      3,
        "downloaded_files": 1,
        "percent":          50.0,
        "speed_mbps":       12.5
      }
    }
  ],
  "total": 1
}
```

The `progress` field is included when either `total_bytes` or `total_files` is greater than 0; individual fields within it are omitted when zero. `percent` is computed from bytes when the byte total is known, and falls back to the file count otherwise. `speed_mbps` is the average since the task started running, not an instantaneous rate. The `error` field is only included when non-empty.

---

### GET /api/v1/tasks/{task_id} — Get Task

**Path parameter:** `task_id` — the ID returned when the task was created.

**Response `200 OK`:** Same structure as a single task object from the list above.

**Error responses:**
- `400 invalid_request` — no task ID in path
- `404 task_not_found` — task does not exist

Task objects include `metadata_available` when at least one item has stored message metadata.

---

### GET /api/v1/tasks/{task_id}/metadata — Get Message Metadata

Returns the normalized Telegram message metadata recorded for every saved file in a Telegram file task. Enable **Settings → Message metadata** before creating the task. Metadata is always stored in the local database. The optional **Write sidecar JSON** setting also writes `<actual-file-path>.meta.json` beside the saved file; Telegram storage skips sidecars.

**Path parameter:** `task_id` — the task whose metadata should be returned.

**Response `200 OK`:**

```json
{
  "task_id": "abc123xyz",
  "items": [
    {
      "index": 1,
      "name": "saved-video.mp4",
      "path": "downloads/saved-video.mp4",
      "metadata": {
        "version": 1,
        "message": {
          "id": 123,
          "chat": { "id": -1001234567890, "title": "Channel" },
          "sender": { "id": 123456789, "name": "Alice" },
          "text": "caption",
          "grouped_id": 999
        },
        "file": {
          "name": "saved-video.mp4",
          "media_type": "document",
          "mime_type": "video/mp4",
          "size": 12345678,
          "width": 1920,
          "height": 1080,
          "duration": 123.4
        }
      }
    }
  ]
}
```

Message text is omitted when **Store message text** is disabled. Access hashes, tokens, and raw Telegram objects are never stored.

**Error responses:**
- `400 invalid_request` — no task ID in path
- `404 task_not_found` — task does not exist
- `404 metadata_not_found` — the task has no recorded metadata

---

### POST /api/v1/tasks/{task_id}/retry — Retry Failed Files

Creates a new task from the failed files of a terminal task. The bot fetches the original messages again, which also refreshes their file references. Supported for Telegram file tasks (`tgfiles`).

**Path parameter:** `task_id` — the task to retry.

**Response `202 Accepted`:**

```json
{ "task_id": "d4f7u1crvimcs4n4j8e1", "status": "queued", "file_count": 2 }
```

**Error responses:**
- `409 task_active` — the task is still queued or running
- `409 nothing_to_retry` — the task has no failed or unfinished files
- `409 storage_missing` / `409 source_unavailable`
- `400 retry_unsupported` — the task type cannot be retried
- `503 client_unavailable` — no Telegram client is running

Task responses include per-file outcomes: list responses carry the total in `failed_count` plus up to five failed items per task in `failed_items`, and the single-task response carries every recorded file in `items`.

---

### POST /api/v1/tasks/{task_id}/cancel — Cancel Task

Cancels a queued or running task.

**Path parameter:** `task_id` — the task to cancel.

**Response `202 Accepted`:**

```json
{ "task_id": "abc123xyz", "status": "cancelled" }
```

**Error responses:**
- `409 task_not_active` — the task is already terminal
- `404 task_not_found` — task does not exist
- `500 cancel_failed` — cancellation failed

---

### DELETE /api/v1/tasks/{task_id} — Delete Task

Deletes a terminal task and its recorded items. Use `POST /api/v1/tasks/{task_id}/cancel` to cancel a queued or running task.

**Path parameter:** `task_id`

**Response `204 No Content`:**
- `409 task_active` — cancel the task before deleting it
- `404 task_not_found` — task does not exist

---

## Task Statuses

| Status | Meaning |
|---|---|
| `queued` | Task is queued and waiting to run |
| `running` | Task is currently executing |
| `completed` | Task finished successfully |
| `partial` | Task finished, but one or more files failed |
| `failed` | Task encountered an error |
| `cancelled` | Task was cancelled through the cancel endpoint |

Queued tasks and tasks interrupted while running keep their creation parameters and are re-enqueued after a restart. Telegram downloads resume from the partial cache; files whose upload already completed are skipped.

---

## Webhook Callbacks

When a `webhook` URL is provided in the create request, SaveAny-Bot sends a `POST` request to that URL once the task reaches `completed`, `partial`, or `failed`.

{{< hint info >}}
Cancelled tasks do **not** trigger a webhook — cancellation is already known to whoever requested it. Each task fires at most one callback.
{{< /hint >}}

The callback is sent asynchronously, so the task is not delayed by a slow or unreachable endpoint.

**Callback request headers:**

```
Content-Type: application/json
User-Agent: SaveAny-Bot/1.0
```

**Callback request body:**

```json
{
  "task_id":      "abc123xyz",
  "type":         "directlinks",
  "status":       "completed",
  "storage_id":   1,
  "storage_name": "local",
  "path":         "downloads",
  "completed_at": "2026-03-11T10:01:00Z",
  "error":        ""
}
```

`completed_at` is only present when status is `completed`, `partial`, or `failed`. `error` is only present when non-empty.

**Retry policy:** Up to 3 attempts. A non-2xx response or a transport error triggers a retry after 100ms, then 400ms. Each request has a 30-second timeout.
