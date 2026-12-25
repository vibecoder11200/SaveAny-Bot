---
title: "Phase 7: Production DB Rehearsal"
status: todo
phase: 7
priority: P1
effort: "5h"
dependencies: [phase-06-test-matrix-and-windows]
---

# Phase 7: Production DB Rehearsal

## Overview

Prove the schema 2→3 upgrade on a copy of the production v1 fork database before `main` is merged. Verify the `merge_forward` column is added, data counts are unchanged, `GET /api/v1/meta` (authenticated) reports schema 3, and the rollback path restores a working pre-merge state. Also prove the reverse case: a DB created by upstream v1.1.0 (schema 2, no fork tables) boots and gains the fork schema through `EnsureForkSchema`. Update the fork's migration guide with the exact rollback SQL.

## Key Insights

- Production is a v1 fork DB at schema 2 (locked decision). The fork's v2 created `saved_file_dedups`, `telegram_saved_files`, fork columns on `users`/`watch_chats`, and partial unique indexes. Upstream's v2 (`AutoMigrate(&User{})` for `merge_forward`) is renumbered to v3 in this plan.
- `database.migrate` refuses a DB whose max applied version is greater than `CurrentSchemaVersion` (`database/migration.go:84-85`). An old fork binary (v2) will refuse the upgraded DB (v3 row) — rollback requires restoring the backup or deleting the v3 row.
- Upstream v1.1.0 expects schema 2. To downgrade an upgraded fork DB to upstream v1.1.0, `DELETE FROM schema_migrations WHERE version = 3` makes upstream see 2; the `merge_forward` column already exists, and fork tables are ignored. To downgrade to the pre-merge fork, restoring the backup is the only supported path (its `CurrentSchemaVersion` is 2 and the v3 row would refuse).
- `docs/fork/migration-v0-to-v1.md:134-139` currently instructs `DELETE FROM schema_migrations WHERE version > 1` for an upstream handoff; it predates upstream schema 2 and must be updated to distinguish upstream v1.1.0 (delete >2 / version 3) from the pre-merge fork.
- The v0→v1 importer is not used in this upgrade (production already v1), but the boot guard must still refuse an accidental v0 data dir.

## Files to Create / Modify

- Modify: `docs/fork/migration-v0-to-v1.md` (schema 3 upgrade + rollback section)
- Verify: `database/db.go` (`EnsureForkSchema`), `database/migration.go`, `database/migration_test.go`
- Create (temporary, not committed): rehearsal script / SQL notes under `plans/261225-2020-migrate-upstream-v110/reports/`
- No production code changes unless the rehearsal exposes a migration defect; then fix it in the owning phase's files and rerun Phase 6's migration tests/matrix.

## Tasks & Steps

1. Obtain a copy of the production data directory (DB + `-wal`/`-shm` if present). Never run the rehearsal against the live file.
2. Record pre-upgrade evidence:
   ```sql
   SELECT COALESCE(MAX(version),0) FROM schema_migrations; -- expect 2
   PRAGMA table_info(users);                            -- merge_forward absent
   SELECT COUNT(*) FROM users;
   SELECT COUNT(*) FROM watch_chats WHERE deleted_at IS NULL;
   SELECT COUNT(*) FROM saved_file_dedups;
   SELECT COUNT(*) FROM telegram_saved_files;
   SELECT COUNT(*) FROM task_records;
   SELECT COUNT(*) FROM dirs; SELECT COUNT(*) FROM rules; SELECT COUNT(*) FROM storages;
   PRAGMA integrity_check;
   ```
3. Back up the copy: stop any process, copy the DB and its WAL/SHM sidecars to a timestamped backup dir; verify the backup opens and `PRAGMA integrity_check` returns `ok`.
4. Start the merged binary against the copy with `--config <copy>/config.toml` (or the fork's config path). Watch the boot log for migration 3 and no errors. This is the **copy→switch** mode: the upgraded copy becomes the new data dir; the old dir stays untouched for instant rollback.
4b. **Switch rehearsal:** stop the service, point it at the upgraded copy (same absolute paths/config edits), start, and verify the smoke. Rollback = stop, point back to the old dir, start the old binary. Record the exact service commands/env used (systemd/compose/binary) so Phase 8's runbook is concrete.
5. Post-upgrade evidence: repeat the counts; `PRAGMA table_info(users)` now includes `merge_forward`; `schema_migrations` max is 3; `GET /api/v1/meta` (Bearer token) returns `schema_version: 3`; `/status` renders.
5b. **Upstream v1.1.0 adoption (red-team #2):** create a second copy shaped like a stock upstream v1.1.0 DB (schema rows 1 and 2; `merge_forward` present; `saved_file_dedups`/`telegram_saved_files` absent; `watch_chats` without fork columns). Boot the fork; assert `EnsureForkSchema` creates both tables, the fork columns, and the partial indexes; then save a file, repeat it (dedup skip), run `/history`, and open a watch. This is the scenario the production copy does not cover.
5c. **Handoff return:** after the documented upstream handoff (`DELETE FROM schema_migrations WHERE version = 3`, optionally dropping fork tables), boot the fork again and assert `EnsureForkSchema` recreates the missing objects without data loss.
6. Functional smoke on the copy:
   - Web login (token and cookie), list users/watch/storages.
   - One `/save` to a test storage; repeat the same file → dedup skip; check `/history`.
   - One web upload to local storage; one to Telegram if available; cancel one upload and verify staging cleanup.
   - Toggle merge-forward on a test user; send 2 media within the window; verify one batch.
   - Restart once: queued/upload tasks resume or fail clearly; watch catch-up runs with cursors.
7. Rollback rehearsal:
   - Stop the bot; restore the backup over the copy; start the pre-merge binary (or the merged binary without v3? use the backup with the pre-merge build if available) and confirm schema 2 boots.
   - For upstream v1.1.0 handoff: on a throwaway copy, `DELETE FROM schema_migrations WHERE version = 3;` start upstream v1.1.0 and confirm it boots and reads users/watch rows.
8. Update `docs/fork/migration-v0-to-v1.md`:
   - Add a "fork v1.1.0 (schema 3)" section: backup, upgrade, verification SQL, rollback (restore backup; old binary refuses v3), upstream handoff (`DELETE ... version = 3`, keep fork tables/ignored).
   - Correct the old `DELETE FROM schema_migrations WHERE version > 1` instruction.
9. Confirm the importer boot guard still refuses a v0 data dir and does not mutate a v1 DB (run the guard test / a manual `--fork-db` attempt on the copy).
10. Record the rehearsal transcript (counts, logs, SQL) in `reports/` for Phase 9.

## Todo

- [ ] Obtain production DB copy
- [ ] Record pre-upgrade schema/counts
- [ ] Back up + integrity check
- [ ] Run merged binary on the copy; migration 3 applies
- [ ] Rehearse copy→switch + rollback to the old dir
- [ ] Record post-upgrade schema/counts/meta
- [ ] Rehearse upstream v1.1.0 DB adoption
- [ ] Rehearse fork return after handoff
- [ ] Functional smoke (dedup, upload, merge-forward, restart)
- [ ] Rollback rehearsal
- [ ] Upstream v1.1.0 handoff rehearsal
- [ ] Update migration docs
- [ ] Verify importer guard
- [ ] Record transcript

## Verification

- Counts before == after (allow expected timestamp/version changes only).
- `merge_forward` present; `PRAGMA integrity_check` ok; `GET /api/v1/meta` schema 3.
- Upstream v1.1.0-shaped DB boots, gains fork tables/columns/indexes, and passes dedup + watch smoke.
- Fork boot after the documented handoff recreates fork objects.
- Copy→switch works: service points at the upgraded copy; rollback points back to the old dir and boots the pre-merge build.
- Upstream v1.1.0 boots after deleting the v3 row.
- No production DB is mutated during the rehearsal.

## Risks

- **WAL copy:** copying only the `.db` while the bot runs can lose recent commits. Stop the bot or use SQLite's backup API/`VACUUM INTO`.
- **Copy→switch path drift:** config paths (session files, cache/temp, storage roots) are absolute in many configs; copying the data dir alone is not enough. Rehearse the exact config diff and the service command, and keep the old dir's config beside it.
- **Rollback misunderstanding:** an old fork binary refuses a v3 DB; document restore-first. Deleting the v3 row only helps upstream v1.1.0 (schema 2), not the old fork (which also expects 2 but will see the v3 row if not deleted; deleting it is equivalent to making the DB schema 2, which the old fork accepts — verify in the rehearsal).
- **Watch cursors:** the upgrade must not reset `last_message_id`; compare cursors before/after.
- **EnsureForkSchema may mask a broken versioned migration:** keep the v2→v3 test in Phase 2 authoritative; the ensure is a compatibility net, not a replacement for correct version rows.

## Success Criteria

- A copy of the production DB upgrades to schema 3 and passes the functional smoke; the service can switch to the copy and back.
- An upstream v1.1.0-shaped DB adopts the fork schema on boot.
- Restore rollback works; upstream handoff works; returning to the fork recreates fork objects.
- `docs/fork/migration-v0-to-v1.md` matches the rehearsed copy→switch steps and rollback.
- `max_upload_size_mb` stays at the chosen 4096 MB default in the upgraded config.
- Rehearsal transcript is recorded.
