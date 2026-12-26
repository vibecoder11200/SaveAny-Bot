# Web upload

`POST /api/v1/uploads` streams a local file to the server, stages it, and
creates an `upload` task that saves it to any configured storage. Added by
upstream v1.1.0; the fork keeps its auth, storage-by-ID resolution and
dedup-off semantics.

## Request

```
POST /api/v1/uploads?storage_id=<id>&filename=<name>[&path=<dir>][&overwrite=true]
Authorization: Bearer <web token>        # or a session cookie + X-CSRF-Token
Content-Type: application/octet-stream
X-Webhook-URL: <optional per-task webhook>
```

- `storage_id` (required) — numeric storage record ID.
- `filename` (required) — reduced to its base name (`../x` becomes `x`).
- `path` — relative destination directory inside the storage. Absolute paths
  and `..` segments are rejected (400).
- `overwrite` — strict boolean; omitted = false. Without it the storage's
  conflict strategy renames (`file_1.ext`).

The body is the raw file. JSON is not accepted.

## Response and task

`201 Created` returns `task_id`, `type: "upload"`, `status: "queued"`,
`storage_id`, `storage_name`, `created_at`. Poll
`GET /api/v1/tasks/{id}` for progress and the final path; the task lists the
saved item and appears in the web console's task view.

## Limits and errors

- `web.max_upload_size_mb` (default **4096**, must be ≥ 1) caps the body;
  over the limit → `413 upload_too_large`, checked from `Content-Length` before
  the body is read and enforced again with `http.MaxBytesReader`.
- Reads stalled for 30 s → `408 upload_timeout`.
- Body shorter than `Content-Length` → `400 incomplete_upload`.
- Staging out of space → `507 insufficient_storage`.
- Unknown storage → `400 task_creation_failed`; Telegram target with no client
  → `503 client_unavailable`.
- Unauthenticated → `401`; cookie session without the CSRF header → `403`.

## Staging, resume and cleanup

The body is written to
`<temp.base_path>/web-upload/<task_id>/payload` (0600). A failed receive removes
the staging directory; the task is created only after the full body is staged.

`taskspec.Upload` persists the staging root, target storage, size, path and
overwrite flag, so an interrupted task resumes after restart. If the staged
file is gone on resume, the task fails with an explicit stat/size error.

Terminal states remove the staging directory: completion, failure, cancellation
(including a cancellation that lands while the task is being interrupted) and
`DELETE /api/v1/tasks/{id}`.

## Fork notes

- Telegram targets are uploaded with `RequireUpload: true`: a `skip_large`
  policy that would drop the file becomes a failed task instead of a silent
  success.
- API-created tasks run with `userID = 0`: content dedup is disabled, no
  `saved_file_dedups` row is written. Telegram's own saved-path ledger still
  records the successful save.
- The upload works in the main, micro and pico images; staging needs a
  writable `temp.base_path` (pico ships no `/tmp` unless mounted).
