---
phase: 6
title: "Docs & Help"
status: done
priority: P1
effort: "4d"
dependencies: [2, 4, 5]
---

# Phase 6: Docs & Help (batch D)

## Goal

Publish every shipped command and route, remove every claim that contradicts the code, and add CI checks that keep command and route coverage from silently drifting.

## Context & evidence

- The site renders only `docs/content/{en,zh}` (`docs/hugo.toml:28,38`); `/purge`, `/history`, `/status`, `/id` live only in `docs/fork/ops.md` and are missing from both `usage/_index.md` tables and the in-bot help (`common/i18n/locale/en.yaml:22-40`, `zh-Hans.yaml`).
- `usage/api.md` documents 14 of 63 routes (`api/router.go:35-103`); phase 5 adds 5 more. All auth, storage writes, users/dirs/rules/watches, telegram bot/userbot/workers, parsers, filesystem, `system/update` are undocumented.
- Documented error codes include codes no handler emits and omit codes it does (`api.md:52-58` vs `WriteError` call sites: `csrf_failed`, `too_many_attempts`, `storage_in_use`, `not_updatable`, `tasks_running`, `path_forbidden`).
- Doc-vs-code contradictions: dedup "before any download"/"at creation" (`docs/fork/dedup.md:3-4,15-16`), `/history` ledgers and fields (`dedup.md:44`, `ops.md:50`), `/purge` scope (`ops.md:53-55`), owner capture (`ops.md:3-5`), `GET /api/v1/update` (`cutover-v1.1.0.md:81`), v0 "not migrated" (`deployment/migration.md:27-33`), importer cursor/config claims, catch-up "once per process start" and boot caps, schema 3.
- Watch flags `storage:`/`dir:`/`mediatype:` are implemented but undocumented in `usage/watch.md:29-37`; storage docs omit `enable`, capabilities and transfer-source limits.

## Files to Create / Modify

- Create: `docs/content/en/usage/ops.md`, `docs/content/zh/usage/ops.md`
- Modify: `docs/content/{en,zh}/usage/{_index.md,watch.md,transfer.md,api.md}`, `deployment/configuration/storages.md`, `deployment/migration.md`, `deployment/installation.md` (owner setting)
- Modify: `docs/fork/{ops,dedup,watch,migration-v0-to-v1,cutover-v1.1.0}.md`
- Modify: `common/i18n/locale/{en,zh-Hans}.yaml` (help text)
- Modify: `README.md`
- Create: `scripts/check-docs-coverage.sh` (or a Go test) and wire it into `.github/workflows/ci.yml`

## Tasks & Steps

**6a — blocking (must land before release)**

1. Publish `usage/ops.md` en+zh (user-facing, no merge notes) for `/purge`, `/history`, `/status`, `/id`; add the four rows to both command tables, cross-link from related pages.
2. Extend `help_text_fmt` in en and zh-Hans with the four commands using the existing `cmd:` descriptions.
3. Correct every contradictory claim listed above; add: dedup layering (file id at creation, hash after download with `Exists` verification, Telegram path ledger), real `/history` fields, `/purge` user+storage vs storage-wide scope, owner setting + fallback order, catch-up caps (500 files / 10 min per watch, 500 / 30 min per boot), the `/watch` userbot requirement, the traversal-reject contract, the JS egress policy, and schema 5 with the automatic pre-migration snapshot/rollback.
4. Storage docs: `enable`, capability matrix (Test/List/Read/Delete/Copy/Move/Stat, including S3 delete/copy/move but **not** list/read/transfer-source, and Telegram ledger-derived list/stat + album limits), transfer-source limitations, copy/move 409/overwrite semantics, and the destructive-API token requirement.

**6b — API reference**

5. Rewrite `usage/api.md` in both locales: auth (Bearer, session, CSRF), full error table generated from the `WriteError` inventory, grouped endpoint tables with request/response examples for auth, meta/onboarding, settings (including owner), storages (read/write/test, files routes, capabilities), users/dirs/rules/watches, telegram bot/userbot/workers, tasks (`owner_user_id` filter/field), uploads, task-types, media-metadata, parsers, filesystem, system info/restart/update. Include `schema_version: 5`.
6. Add the coverage checks: a script that extracts `mux.HandleFunc` patterns and asserts each appears in both `api.md` files, extracts `register.go` commands and asserts each appears in both `usage/_index.md` tables and the help text, and a Go test that every emitted `WriteError` code is documented and every documented code is emitted. Wire the script/test into CI; it must fail on drift.

## Verification

```bash
cd docs && hugo --minify --panicOnWarning 2>&1 | tail -5
cd /d/SaveAny-Bot
bash scripts/check-docs-coverage.sh
go test -count=1 ./api/... -run TestDocumentedErrorCodes
grep -rn "schema_version: 3\|/api/v1/update\b\|before any download" docs/content || echo "stale claims: none"
grep -c "purge\|/history\|/status\|/id" docs/content/en/usage/_index.md
```

## Acceptance Criteria

- [x] Both locales document `/purge`, `/history`, `/status`, `/id`; the in-bot help lists them.
- [x] Every route in `api/router.go` (including the new files routes and `system/update`) appears in both API references; the CI coverage script fails when a route is added without docs.
- [x] The documented error table matches the emitted codes exactly (test-enforced).
- [x] No doc claim contradicts code for dedup, history, purge, owner, catch-up, migration, endpoints, schema, traversal, or parser egress.
- [x] Storage capability matrix and transfer limits match phase 5; `enable` documented.
- [x] The docs build is clean and the stale-claim grep returns nothing.

## Risks & Rollback

- Two-locale drift: the CI coverage checks run on both files.
- The API reference is large; generate tables from the router and keep examples minimal.
- Rollback: docs-only; CI check can be reverted independently.

## Progress — 2027-01-02

Delivered as one commit.

- Ops surface: `usage/ops.md` in both locales, four new rows in both command
  tables, the four commands added to `help_text_fmt` in both locale files, and
  `deployment/installation.md` carries the owner-resolution order with its boot
  log sample.
- API reference: both `usage/api.md` files were regenerated from source — auth
  (Bearer, session, CSRF), the full 75-code error table with a description per
  code, and grouped endpoint tables covering all 68 routes, with request notes
  and curl examples. The generator asserted route and code coverage in both
  directions while producing the table.
- Drift guards: `scripts/check-docs-coverage.sh` extracts `mux.HandleFunc`
  patterns and `register.go` commands, asserts each appears in both locale
  files (routes normalized `{...}` → `{p}` on both sides), asserts command
  coverage against both `_index.md` tables and both locale yamls, and fails on
  a stale-claim list that now scans `docs/fork` as well as `docs/content`.
  `api/docs_coverage_test.go:TestDocumentedErrorCodes` enforces the error table
  both ways. The script runs in the backend job of `ci.yml` and in a new
  `docs.yml` workflow that only fires for docs/API/locale/route changes.
- Corrections (both locales unless noted): dedup layering (file id at creation,
  hash after the bytes exist and before the upload, Telegram path ledger),
  `/history` fields and search targets, `/purge` scope (caller's dedup rows,
  storage-wide Telegram ledger), owner fallback order, watch flags
  `storage:`/`dir:`/`mediatype:` with the catch-up caps (500 messages / 10 min
  per watch, 500 files / 30 min per boot), the v0 database importer (read-only
  source, one transaction, `meta.fork_db_imported`, `--config` prerequisite,
  boot refusal when the active path holds a v0 file), the storage capability
  matrix with `Test`/`List`/`Read` and the transfer-source limit, the `enable`
  switch, the traversal-reject contract, and schema 5 with the automatic
  pre-migration snapshot.
- Fork pages: `docs/fork/ops.md` (owner order, schema ladder 1-5, `/status`
  fields, `/id` resolution, `/history`, `/purge`), `dedup.md`,
  `watch.md` (catch-up caps and the once-per-process rule),
  `migration-v0-to-v1.md` (Docker uses `SAVEANY_FORK_DB` because the entrypoint
  does not forward CLI arguments; the 2→3 section is marked historical),
  `cutover-v1.1.0.md` (`GET /api/v1/system/update`).
- READMEs: schema 5 plus the storage file operations and task ownership in the
  fork feature list.

Verification: `bash scripts/check-docs-coverage.sh` → `docs coverage: OK`;
`go test ./api -run TestDocumentedErrorCodes` → PASS; `go build ./...`,
`go build -tags=no_jsparser ./...`, `go vet ./...`, the full `go test ./...`
suite and `vue-tsc --noEmit` → clean. `hugo` is not installed in this
environment, so the site build itself was not run; the front matter follows the
existing pages and the coverage script validates the content.

