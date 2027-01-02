---
title: "Migrate from v0"
weight: 15
---

# Migrate from v0

v1 stores configuration in a local SQLite database. On first startup, it imports a legacy v0 `config.toml` once, then all settings are managed from the web console.

This fork also carries the v0 database over. Pointing `--fork-db` (or `SAVEANY_FORK_DB`) at a copy of the v0 file imports users, directories, rules, watched chats with their catch-up cursors, the dedup ledger and the Telegram saved-path ledger in one transaction. In-flight tasks and the gotgproto session files are not portable: drain the queue first, and expect to sign in again.

v1 does not migrate Telegram sessions. The v0 `session.db` and `usersession.db` files were created by gotgproto and are no longer read. The bot signs in again with the configured token, and an enabled Userbot must sign in again from the web console. Back up all existing files before upgrading.

## 1. Stop and back up

Stop v0 and back up the configuration, data, and downloads:

```bash
docker compose down
cp -a config.toml data downloads /path/to/backup/
```

For a binary deployment, stop the process and back up the same directories.

Do not run v0 and v1 at the same time, and never share one `data/` directory between two instances.

## 2. Copy the v0 database aside

v1 never opens the v0 database in place. A database file at the configured path that carries the v0 tables makes the process refuse to start, because opening it would migrate the only rollback artifact in place. Copy it instead, and import the copy:

```bash
mkdir -p data-v1 backups
cp data/saveany.db backups/v0-saveany.db
```

| v0 file | v1 | Purpose |
|---|---|---|
| `data/saveany.db` | imported once from the copy (`--fork-db`); the original stays as the backup and rollback artifact | Users, directories, rules, watched chats with their cursors, the dedup ledger and the Telegram saved-path ledger. Rows of in-flight tasks are counted and reported, not imported. |
| `data/session.db`, `data/usersession.db` | ignored | Delete after confirming they are backed up. |

The import reads the source read-only, lands in one transaction of the new database and writes the `meta.fork_db_imported` marker, so a re-run is a no-op and a failed import leaves the new database unchanged. `--config` is required for a meaningful import: the storage names recorded in v0 are mapped onto the storage rows the `config.toml` import creates, and when none of the referenced names resolve the importer refuses and writes no marker. Rows whose storage name does not resolve are skipped and counted in the summary.

v1 uses new session files:

| File | Purpose |
|---|---|
| `data/bot_session.db` | Bot session |
| `data/userbot_session.db` | Userbot session |

The bot signs in again with the configured token. If the Userbot is enabled, sign in again on the Telegram page later.

## 3. Import on first startup

v1 must be able to read the legacy `config.toml` during its first startup, and it needs the v0 database copy to import. Keep the mount for one run:

```yaml
services:
  saveany-bot:
    image: ghcr.io/vibecoder11200/saveany-bot:latest
    restart: unless-stopped
    ports:
      - "28080:28080"
    environment:
      SAVEANY_LISTEN: 0.0.0.0:28080
      SAVEANY_FORK_DB: /backups/v0-saveany.db
    volumes:
      - ./data-v1:/app/data
      - ./config.toml:/app/config.toml:ro
      - ./backups:/backups:ro
      - ./downloads:/app/downloads
      - ./cache:/app/cache
```

`SAVEANY_FORK_DB` is the environment form of `--fork-db`; the container entrypoint does not forward command-line arguments, so use the variable there. Mount a fresh `data/` directory: mounting the old one puts the v0 file back at the active database path, which is refused for the reason above.

```bash
docker compose up -d
docker compose logs -f saveany-bot
```

For a binary deployment:

```bash
./saveany-bot --config /path/to/config.toml --fork-db /backups/v0-saveany.db
```

Without `--config`, v1 checks `./config.toml` and then `/etc/saveany/config.toml`.

The startup log reports both imports (`Legacy configuration imported into the database`, then `Fork database imported` with the per-table counts). After that, remove the `config.toml` and `--fork-db` inputs and restart; v1 writes an import marker for each and will not import either again. The legacy `db.session` and `telegram.userbot.session` values are ignored; v1 always uses the new session file paths.

## 4. Sign in and verify

The startup log prints a direct Web UI URL with an access token; open it to sign in. If `SAVEANY_ADMIN_PASSWORD` was not set on the first run, the fallback admin password is printed in the log as well:

```bash
docker compose logs saveany-bot | grep -E "Web UI available at|Generated web admin password"
```

Open **Guide** after signing in and verify:

- The bot has reconnected with the current token.
- If the Userbot is enabled, it has signed in again and shows its account.
- At least one storage is enabled and has no initialization error.
- The Users list contains your old accounts. Old users that were not present in the v0 config are disabled; enable them manually if needed.
- Storages, users, and settings imported from `config.toml` are present.
- Directories, rules and watched chats imported from the v0 database are present; `/watch` lists the watches with the storage, directory and media-type filters they carried.
- `/history stats` shows ledger totals, including v0-era saves.

Then send a file or Telegram message link to the bot and confirm a task completes.

## 5. After migration

- Later changes to `config.toml` are **ignored**. Use the web console.
- MinIO storage entries are converted to `s3` on startup; review their endpoint, credentials, and bucket in the web console.
- Back up the entire `data/` directory before updates and keep the Docker volume.
- Update Docker with `docker compose pull && docker compose up -d`.
- If you change the Bot token, delete `data/bot_session.db` before restarting to avoid an old session mismatch.

## Troubleshooting

**Nothing was imported**

Check that the config path is correct and the file is valid TOML. The import marker is written only after a successful import. Existing storage names and settings groups are not overwritten.

**The v0 database was not imported**

Read the startup log: a missing marker means the import ran and failed. The usual causes are a missing `--config` (the storage rows the v0 names map to come from the config import, so the importer refuses without them) and a storage name no longer present in the config. Fix the input and restart; the import retries until a run succeeds.

**A legacy session was not migrated**

v1 does not read the old gotgproto `session.db` or `usersession.db`. The bot signs in again with the current token; if the Userbot is enabled, sign in again on the Telegram page. Keep the old files in your backup and delete them when they are no longer needed.

**Local storage paths stopped working**

v0 resolved local storage paths relative to the process working directory. In Docker this is usually `/app`; make sure `downloads/` is still mounted at the same path.

**The admin password is unknown**

Find `Generated web admin password` in the first startup log. Only a hash is stored, so the password cannot be recovered from the database. If the log is gone, back up the database, delete the `auth` setting, and restart to generate a new password.

## Related

- [Installation and updates](../installation)
- [Web console configuration](../configuration/)
- [Usage](../../usage/)
