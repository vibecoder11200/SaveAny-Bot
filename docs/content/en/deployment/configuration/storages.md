---
title: "Storage Configuration"
---

# Storage Configuration

Add storages on the **Storages** page in the web console and fill in the fields below. Every storage also has an `enable` switch: a disabled storage keeps its record and its name, but it is not loaded, so no command, rule, transfer or API call can target it until it is enabled again.

Storage names can contain spaces, Unicode, and symbols (up to 64 characters, excluding control characters). Quote names containing spaces when using bot commands such as `/dirs` or `/transfer`. Rename a storage on the same page at any time; user defaults, directories, rules, and storage filters reference the stable storage ID, so they are unaffected by the name change.

## Conflict handling

A save never replaces an existing file unless an overwrite was requested. When the target name is taken, the file is stored under the next free name (`photo_1.jpg`, `photo_2.jpg`, and so on), and the task, its metadata sidecar, and the history row all record that resolved name. Each backend detects the conflict in its own way: local disk, S3, WebDAV and Telegram claim the name before writing (Telegram through its save ledger), Alist uploads beside the destination and publishes the file with a no-clobber rename, and Rclone uploads to a staging name and moves it into place. For Alist and Rclone the re-check and the publish happen inside one process-wide lock, so two concurrent saves from this bot never overwrite each other; another program writing the same path at the same moment can still win, and the next save resolves that by choosing another name.

## File operations

Each backend supports the operations it can actually perform, and the API and the
console read that list from the live instance instead of a table:

| Backend | Test | Stat | List | Read | Delete | Copy | Move |
|---|---|---|---|---|---|---|---|
| local | yes | yes | yes | yes | files only | yes | yes (rename) |
| Alist | yes | yes | yes | yes | files only | yes | yes |
| WebDAV | yes | yes | yes | yes | files only | yes | yes |
| S3 | yes | yes | no | no | yes | yes (server-side) | copy + delete |
| Rclone | yes | yes | yes | yes | yes | yes | `moveto` |
| Telegram | yes | yes (ledger) | yes (ledger) | no | mapped rows only | forward | copy + delete |

`Test` backs the connection check on the Storages page. `Read` is what a transfer
source needs, so an S3 or Telegram storage can be a transfer destination but not
a transfer source, and such a transfer is refused before it starts. S3 has no
listing either, so browsing a directory on an S3 storage answers `not_supported`
while saving, stat, delete, copy and move work.

Deletion is never recursive. A directory path is refused by every backend, so a
single request cannot remove a tree; WebDAV collections are refused before the
request is sent because a collection `DELETE` is recursive by specification.

Copies and moves never pick a name on their own. An occupied target answers a
conflict unless the caller asks to overwrite it, and overwriting replaces the
target instead of leaving both files. S3, Rclone and Telegram cannot move
atomically: they copy and then delete, and the move is recorded in the database
before the copy and cleared after the delete. A start that finds such a record
finishes the move — it removes the source when the target holds the same object,
and abandons the record when the target holds something else so the source is
never deleted by mistake.

Deleting a file also drops its dedup and saved-path rows, so saving the same
content again works instead of being skipped as already present.

Telegram listing and stat come from the saved-path ledger, not from the chat:
only paths this bot recorded are visible. Telegram can only act on the paths it
saved after message ids were recorded. A row saved by an older release, or a
split upload where one path became several messages, has no single message to
change: stat and listing work, while delete, copy and move answer
`not_supported`. Those files stay in the chat and can still be re-sent. Saves
land in the configured chat and forum topic; an album sent to Telegram storage
is one media group of at most 10 items, and an oversized video that has to be
split becomes several messages that the ledger records as one unmapped path.

The browser in the console, and the storage file routes of the API, need an
explicit `web.api_token` for the destructive operations. Without it they answer
`403 not_configured` rather than accepting the process token that is printed at
boot.

## Alist

`type=alist`

Stream mode is not supported.

```text
url = "https://alist.example.com" # URL of Alist
username = "your_username"  # Username for Alist
password = "your_password" # Password for Alist
base_path = "/path/saveanybot" # Base path in Alist, all files will be stored under this path
token_exp = 3600 # Auto-refresh time for Alist access token, in seconds
upload_response_header_timeout = 0 # Seconds to wait for response headers after the upload body is sent; 0 disables the limit
token = "your_token" 
# Access token for Alist, optional, if not set, username and password will be used for authentication.
# When using token authentication, the token cannot be automatically refreshed
```

## Local Disk

`type=local`

```text
base_path = "./downloads" # Base path for local storage, all files will be stored under this path
```

Storage paths are always relative to `base_path`. A path that would climb out of it — `..` segments, an absolute path, a Windows drive prefix or a NUL byte — is rejected instead of being written, so a crafted file name cannot create, move or delete anything outside the storage root.

## WebDAV
`type=webdav`

```text
url = "https://webdav.example.com" # URL of WebDAV
username = "your_username"  # Username for WebDAV
password = "your_password" # Password for WebDAV
base_path = "/path/to/webdav" # Base path in WebDAV, all files will be stored under this path
upload_response_header_timeout = 0 # Seconds to wait for response headers after the upload body is sent; 0 disables the limit
```

Write-through WebDAV/Alist backends may receive the request body and continue uploading or finalizing before returning response headers. If large uploads consistently time out after 30 seconds, keep the default `0` or configure a larger value.

## S3

`type=s3`

Stream mode is not supported: a streamed transfer is staged on disk before it is uploaded, so a failed upload can be retried without a second download.

```text
endpoint = "https://s3.example.com" # Endpoint for S3, defaults to AWS S3 endpoint if not set
region = "us-east-1" # Region for S3, defaults to us-east-1 if not set
access_key_id = "your_access_key_id" # Access key ID for S3
secret_access_key = "your_secret_access_key" # Secret access key for S3
bucket_name = "your_bucket_name" # Bucket name for S3
base_path = "/path/to/s3" # Base path in S3, all files will be stored under this path
virtual_host = false # Use virtual-host style URL, default is false
```

`region` is signed verbatim in every request, so an empty value is replaced by `us-east-1` rather than sent empty. Leaving `endpoint` empty derives the AWS endpoint from the region (`https://s3.amazonaws.com` for `us-east-1`, `https://s3.<region>.amazonaws.com` otherwise).

Example of virtual-host-style URL:

```
https://your_bucket_name.s3.example.com/path/to/s3/your_file
```

Example of path-style URL (when `virtual_host` is false):

```
https://s3.example.com/your_bucket_name/path/to/s3/your_file
```

If you are using a third-party S3-compatible service, it usually uses path-style URLs. AWS S3 typically uses virtual-host-style URLs. Please refer to your S3-compatible service documentation for details.

## Telegram

`type=telegram`

Stream mode is not supported.

```text
chat_id = "-1001234567890" # Bot API chat ID (positive for users, negative for basic groups, -100... for channels/supergroups)
topic_id = 0 # Forum topic root message ID; 0 = no topic routing. Every send replies to this root message, which is how a topic is addressed.
force_file = false # Force sending as file, default is false
skip_large = false # Skip large files, default is false. If enabled, files exceeding Telegram's limit will not be uploaded.
split_large_video = false # Losslessly split oversized videos into one album of up to 10 independently playable parts. Falls back to ZIP parts on failure or when more than 10 parts are required.
split_size_mb = 0 # Split size in MB. 0 uses the uploader account limit: 2000 MB for bots/regular users and 4000 MB for Premium users. Oversized non-video files use ZIP parts. Ignored when skip_large is true.
use_metadata_caption = false # Use metadata text as caption when the live source caption is absent
use_metadata_album = false # Use metadata grouped_id to preserve source media groups when live grouping is absent
rate_limit = 0 # Seconds between sends, 0 uses the default (2)
rate_burst = 0 # Burst size for the rate limit, 0 uses the default (1)
```

When message metadata is enabled, Telegram storage consumes it directly instead of uploading a `.meta.json` file. `use_metadata_caption` restores the original message text as the caption when the live source caption is unavailable; `use_metadata_album` uses metadata `grouped_id` to send the files as a media group when live grouping is unavailable. Both options are off by default. For albums, the caption is attached only to the first item, matching Telegram client behavior.

## Rclone

`type=rclone`

Supports multiple cloud storage services through the [rclone](https://rclone.org/) command-line tool. You need to install rclone and configure remote storage first.

```text
# Remote name configured in rclone, can be any remote defined in rclone.conf
remote = "mydrive"
# Base path in the remote storage, all files will be stored under this path
base_path = "/telegram"
# Path to rclone config file, optional, leave empty to use default path (~/.config/rclone/rclone.conf)
config_path = ""
# Additional flags to pass to rclone commands, optional
flags = ["--transfers", "4", "--checkers", "8"]
```

### Configuring rclone Remote

First, you need to configure an rclone remote. Run `rclone config` for interactive configuration, or directly edit the `rclone.conf` file.

rclone supports many cloud storage services, including but not limited to:
- Google Drive
- Dropbox
- OneDrive
- Amazon S3 and compatible services
- SFTP
- FTP
- For more services, please refer to the [rclone official documentation](https://rclone.org/overview/)

### Usage Examples

After configuring Google Drive, add a storage of type `rclone` on the **Storages** page with fields such as:

```text
name = "GoogleDrive"
remote = "gdrive"
base_path = "/SaveAnyBot"
```

If using a custom rclone config file:

```text
name = "MyRemote"
remote = "myremote"
base_path = "/backup"
config_path = "/path/to/rclone.conf"
flags = ["--progress"]
```
