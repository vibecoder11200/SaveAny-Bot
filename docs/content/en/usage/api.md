---
title: "HTTP API"
weight: 30
---

# HTTP API

Everything the web console does goes through this JSON API, so anything the
console can do can be scripted. Requests and responses are JSON; the only
non-JSON response is the redirect that `GET /api/v1/auth/token` issues after it
opens a session. The API lives under `/api/v1` on the same listener as the
console.

## Authentication

Two credentials are accepted:

- **Bearer token.** Send `Authorization: Bearer <token>`. The token is
  `web.api_token` when it is set, otherwise the random token printed at boot and
  shown in **Settings → Web**.
- **Session cookie.** `POST /api/v1/auth/login` with the password sets an
  `HttpOnly` session cookie. Every write from a cookie session must repeat the
  CSRF token from `GET /api/v1/auth/me` in the `X-CSRF-Token` header; a missing
  or wrong value answers `403 csrf_failed`. Bearer requests need no CSRF header.

`GET /health`, `GET /api/v1/auth/token` and `POST /api/v1/auth/login` are the
only public routes. Everything else answers `401 unauthorized` without a
credential.

The destructive storage routes (`DELETE …/files` and `POST …/files/{copy,move}`)
additionally require an **explicitly configured** `web.api_token`: with only the
process token they answer `403 not_configured`. Every accepted call is
audit-logged with the credential kind, the storage, the paths and the outcome.

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/tasks
```

```bash
# Password login: keep the cookie, then reuse its CSRF token on writes.
curl -c cookies.txt -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"password":"..."}'
curl -b cookies.txt http://localhost:8080/api/v1/auth/me
```

## Errors

Failures answer `{"error": "<code>", "message": "<detail>"}` with the status in
the table below. Validation failures may add `fields` for per-field messages.

| Code | Status | Meaning |
|---|---|---|
| `already_latest` | 409 | the release being applied is already the running one |
| `bot_restart_failed` | 409 | the bot could not be restarted |
| `bot_start_failed` | 400 | the bot could not start |
| `bot_stop_failed` | 409 | the bot could not be stopped |
| `cancel_failed` | 500 | the task could not be cancelled |
| `client_unavailable` | 503 | the needed Telegram client is not running |
| `csrf_failed` | 403 | a cookie session sent a write without the CSRF header |
| `dir_exists` | 409 | the directory is already registered for that user and storage |
| `file_not_found` | 404 | the storage path does not exist |
| `incomplete_upload` | 400 | the upload was not completed before the task was created |
| `install_failed` | 400 | the parser plugin could not be installed |
| `insufficient_storage` | 507 | the destination has no room for the upload |
| `internal_error` | 500 | an unexpected failure; the message carries the detail |
| `invalid_credentials` | 401 | the password is wrong |
| `invalid_path` | 400 | the path is empty, a directory, or escapes the storage base |
| `invalid_request` | 400 | the body, id or parameter could not be parsed |
| `invalid_token` | 401 | the access token is wrong |
| `invalid_upload_limit` | 500 | the configured upload limit could not be parsed |
| `major_upgrade_required` | 409 | the update needs a manual major upgrade |
| `metadata_extraction_failed` | 400 | the supplied media metadata could not be normalized |
| `metadata_not_found` | 404 | the task has no stored media metadata |
| `missing_bot_token` | 400 | no bot token is configured |
| `no_release` | 404 | no release matches the update request |
| `not_configured` | 403 | the operation needs an explicit web.api_token |
| `not_found` | 404 | no route matches the request |
| `not_supported` | 501 | the backend cannot perform the operation on this path |
| `not_updatable` | 409 | the running build cannot update itself (development build or missing permission) |
| `nothing_to_retry` | 409 | the task has no failed item to retry |
| `parser_disabled` | 409 | the parser plugin is disabled |
| `password_change_failed` | 400 | the password change was rejected |
| `path_forbidden` | 403 | the path is outside the browsable area |
| `path_not_found` | 404 | the filesystem path does not exist |
| `path_unavailable` | 400 | the requested path is not usable by the parser |
| `read_failed` | 500 | the upload could not be read |
| `retry_failed` | 500 | the retry could not be enqueued |
| `retry_unsupported` | 400 | the task type or state cannot be retried |
| `session_cleanup_failed` | 500 | expired sessions could not be removed |
| `settings_update_failed` | 400 | a settings value was rejected by validation |
| `snapshot_failed` | 500 | the pre-migration database snapshot could not be written |
| `source_unavailable` | 409 | the transfer or resend source is not available |
| `storage_create_failed` | 400 | the storage configuration is invalid |
| `storage_delete_failed` | 400 | the storage could not be deleted |
| `storage_exists` | 409 | a storage with that name already exists |
| `storage_in_use` | 409 | the storage is referenced by a rule, watch or directory |
| `storage_missing` | 409 | the referenced storage does not exist |
| `storage_not_found` | 404 | no loaded storage has that id |
| `storage_operation_failed` | 502 | the backend rejected the file operation |
| `storage_update_failed` | 400 | the storage update is invalid |
| `sync_failed` | 409 | the peer sync could not run |
| `target_exists` | 409 | the copy or move target already exists and overwrite was not requested |
| `task_active` | 409 | the task is still queued or running |
| `task_creation_failed` | 400 | the task parameters were rejected |
| `task_not_active` | 409 | the task is not queued or running |
| `task_not_found` | 404 | no task has that id |
| `tasks_running` | 409 | tasks are running, so the process cannot restart yet |
| `too_many_attempts` | 429 | the login limiter refuses more attempts |
| `unauthorized` | 401 | no valid token and no session cookie |
| `update_check_failed` | 502 | the release feed could not be read |
| `update_failed` | 500 | the update could not be applied |
| `upload_failed` | 500 | the upload could not be stored |
| `upload_timeout` | 408 | the upload took longer than the limit |
| `upload_too_large` | 413 | the upload exceeds the configured limit |
| `user_exists` | 409 | the user already exists |
| `user_not_found` | 404 | no user has that id |
| `userbot_login_failed` | 409 | the userbot login step failed |
| `userbot_logout_failed` | 500 | the userbot could not log out |
| `validation_failed` | 400 | a request field was rejected; `fields` names it |
| `watch_exists` | 409 | the chat is already watched by that user |
| `watch_not_found` | 404 | no watch matches that user and chat |
| `worker_create_failed` | 409 | the worker could not be created |
| `worker_disabled` | 400 | the worker is disabled |
| `worker_not_found` | 404 | no worker has that id |
| `worker_session_cleanup_failed` | 500 | the worker session files could not be removed |
| `worker_start_failed` | 500 | the worker could not start |
| `worker_update_failed` | 409 | the worker update is invalid or conflicts with its state |

## Endpoints

Every route below requires authentication except the three public ones listed
above. `{id}`, `{storage_id}`, `{dirID}`, `{ruleID}`, `{chatID}` and `{flow}` are
path parameters; task ids are path parameters too. Bodies are JSON.

### Request notes

- `POST /api/v1/tasks` takes `{"type": "<task type>", "storage_id": 1, ...}`;
  `GET /api/v1/task-types` lists the per-type parameters and which are required.
  `path`, `dir_id` and `conflict_strategy` are shared by every type.
- `GET /api/v1/tasks` accepts `status`, `type`, `limit`, `offset` and
  `owner_user_id`. `owner_user_id` is a view filter: omit it for every owner,
  pass `0` for ownerless rows. It is not an authorization boundary — cancel,
  retry and delete stay admin-wide.
- `POST /api/v1/uploads` streams a file and creates an upload task from it; the
  body is the file, and the storage selection travels in the query or headers
  the console sends.
- `PUT /api/v1/settings/{group}` takes the group's keys; secrets that come back
  masked (`__MASKED__`) must be omitted to keep the stored value.
- Worker and userbot login routes act on Telegram clients, not on stored data:
  they fail with `client_unavailable` when the client is not running.

### Example: create a direct-links task

```bash
curl -X POST http://localhost:8080/api/v1/tasks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"type":"directlinks","storage_id":1,"path":"downloads","urls":["https://example.com/file.zip"]}'
```

```json
{
  "task_id": "c8f0...",
  "status": "queued",
  "type": "directlinks"
}
```

### Example: change the owner chat

```bash
curl -X PUT http://localhost:8080/api/v1/settings/web \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_chat_id": 123456789}'
```

The value must be an enabled whitelisted user, and `0` clears it. Without an
explicit owner the bot falls back to the value an earlier boot captured, then to
the first whitelisted user by `users.id`.

### Example: check for an update

```bash
curl -f -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/system/update | jq .
```

`GET` reports the available release; `POST` applies it. `POST` writes the
pre-migration database snapshot first and answers `snapshot_failed` instead of
updating when that snapshot cannot be verified.


## Endpoint reference

### Authentication

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/api/v1/auth/login` | Exchange the password for a session cookie |
| `GET` | `/api/v1/auth/token` | Open a session from the access token in the query |
| `POST` | `/api/v1/auth/logout` | Drop the current session |
| `GET` | `/api/v1/auth/me` | Report the signed-in session |
| `POST` | `/api/v1/auth/password` | Change the console password |
| `GET` | `/health` | Liveness probe with the version (public) |

### Meta, onboarding and settings

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/meta` | Capability vocabulary and schema version |
| `GET` | `/api/v1/onboarding` | Whether first-run setup is complete |
| `GET` | `/api/v1/settings` | Read every settings group, secrets masked |
| `PUT` | `/api/v1/settings/{group}` | Update one settings group |

### Storages

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/storages` | List loaded storages |
| `POST` | `/api/v1/storages` | Create a storage |
| `PUT` | `/api/v1/storages/{storage_id}` | Update a storage |
| `DELETE` | `/api/v1/storages/{storage_id}` | Delete a storage |
| `POST` | `/api/v1/storages/{storage_id}/test` | Test a storage connection |
| `GET` | `/api/v1/storages/{storage_id}/files` | List a directory with capabilities |
| `GET` | `/api/v1/storages/{storage_id}/files/stat` | Describe one path |
| `DELETE` | `/api/v1/storages/{storage_id}/files` | Delete one file (explicit token) |
| `POST` | `/api/v1/storages/{storage_id}/files/copy` | Copy one file (explicit token) |
| `POST` | `/api/v1/storages/{storage_id}/files/move` | Move one file (explicit token) |

### Users, directories, rules and watches

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/users` | List users |
| `POST` | `/api/v1/users` | Create a user |
| `PUT` | `/api/v1/users/{id}` | Update a user |
| `DELETE` | `/api/v1/users/{id}` | Delete a user |
| `GET` | `/api/v1/users/{id}/dirs` | List the user's storage directories |
| `POST` | `/api/v1/users/{id}/dirs` | Add a directory for the user |
| `DELETE` | `/api/v1/users/{id}/dirs/{dirID}` | Remove a directory |
| `GET` | `/api/v1/users/{id}/rules` | List the user's rules |
| `POST` | `/api/v1/users/{id}/rules` | Create a rule |
| `POST` | `/api/v1/users/{id}/rules/presets` | Import rule presets |
| `DELETE` | `/api/v1/users/{id}/rules/{ruleID}` | Delete a rule |
| `GET` | `/api/v1/users/{id}/watches` | List the user's watched chats |
| `POST` | `/api/v1/users/{id}/watches` | Watch a chat for the user |
| `DELETE` | `/api/v1/users/{id}/watches/{chatID}` | Stop watching a chat |

### Telegram clients

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/telegram/status` | Bot, userbot and worker state |
| `POST` | `/api/v1/telegram/bot/start` | Start the bot |
| `POST` | `/api/v1/telegram/bot/stop` | Stop the bot |
| `POST` | `/api/v1/telegram/bot/restart` | Restart the bot |
| `POST` | `/api/v1/telegram/userbot/login` | Begin a userbot login |
| `POST` | `/api/v1/telegram/userbot/login/{flow}/code` | Submit the login code |
| `POST` | `/api/v1/telegram/userbot/login/{flow}/password` | Submit the two-step password |
| `DELETE` | `/api/v1/telegram/userbot/login/{flow}` | Cancel a login |
| `POST` | `/api/v1/telegram/userbot/logout` | Sign the userbot out |
| `POST` | `/api/v1/telegram/userbot/sync-peers` | Refresh the userbot peer cache |
| `GET` | `/api/v1/telegram/workers` | List bot workers |
| `POST` | `/api/v1/telegram/workers` | Create a worker |
| `PUT` | `/api/v1/telegram/workers/{id}` | Update a worker |
| `DELETE` | `/api/v1/telegram/workers/{id}` | Delete a worker |
| `POST` | `/api/v1/telegram/workers/{id}/start` | Start a worker |
| `POST` | `/api/v1/telegram/workers/{id}/stop` | Stop a worker |
| `POST` | `/api/v1/telegram/workers/{id}/test` | Probe a worker |

### Tasks and uploads

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/tasks` | List task records with filters |
| `POST` | `/api/v1/tasks` | Create a task |
| `GET` | `/api/v1/tasks/{id}` | Read one task |
| `GET` | `/api/v1/tasks/{id}/metadata` | Read a task's Telegram metadata |
| `POST` | `/api/v1/tasks/{id}/cancel` | Cancel a queued or running task |
| `POST` | `/api/v1/tasks/{id}/retry` | Retry a failed task |
| `DELETE` | `/api/v1/tasks/{id}` | Delete a finished task record |
| `POST` | `/api/v1/uploads` | Upload a file as a task |
| `GET` | `/api/v1/task-types` | List task types and their parameters |
| `GET` | `/api/v1/media-metadata` | Normalize Telegram media metadata |

### Parsers, filesystem and system

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/parsers` | List installed parser plugins |
| `POST` | `/api/v1/parsers` | Install a parser plugin |
| `GET` | `/api/v1/filesystem` | Browse the server filesystem |
| `GET` | `/api/v1/system/info` | Version, runtime and paths |
| `POST` | `/api/v1/system/restart` | Restart the process |
| `GET` | `/api/v1/system/update` | Check for a release |
| `POST` | `/api/v1/system/update` | Apply an update |

