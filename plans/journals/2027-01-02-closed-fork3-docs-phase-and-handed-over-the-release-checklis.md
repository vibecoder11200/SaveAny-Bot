---
title: Closed fork.3 docs phase and handed over the release checklist
date: 2027-01-02
summary: "Phase 6 published every command, route and error code with CI coverage guards; phase 7 runbook and approval checklist written, nothing tagged or deployed."
---

# Closed fork.3 docs phase and handed over the release checklist

## What happened

Closed the docs phase of the fork.3 gap plan, then prepared the release handover.

`ak-cook` on `plans/261226-2134-close-feature-gaps/plan.md` had phases 1-5
committed. This session finished phase 6 and wrote the phase 7 runbook.

Phase 6 shipped two things the audit said were missing: `usage/ops.md` for
`/purge`, `/history`, `/status` and `/id` in both locales (plus the four rows in
both command tables and in `help_text_fmt`), and a regenerated `usage/api.md`
covering all 68 routes and 75 error codes. Drift is now guarded by
`scripts/check-docs-coverage.sh` (routes, commands, help text, stale-claim
patterns across `docs/content` and `docs/fork`) and by
`api/docs_coverage_test.go`, both wired into `ci.yml` plus a path-filtered
`docs.yml`.

The claim corrections needed real source checks rather than reading the docs:
the importer (`settings.ImportLegacyDB`, `boot/legacydb.go`) refuses a v0
database at the active path and imports a copy behind
`meta.fork_db_imported`; `/purge` clears the caller's dedup rows but the Telegram
ledger storage-wide; the hash dedup layer runs after the download, not at
creation; the owner resolves `web.owner_chat_id` -> `meta.owner_chat_id` ->
first whitelisted by `users.id`; the catch-up caps are 500 messages / 10 minutes
per watch and 500 files / 30 minutes per boot.

## Decisions

- Docker docs use `SAVEANY_FORK_DB` instead of `--fork-db`, because
  `entrypoint.sh` execs the binary without forwarding arguments. Changing the
  entrypoint would be a behaviour change outside the docs phase, so it was
  documented rather than fixed.
- Historical runbook sections stay, but state the release schema explicitly
  ("3 for this jump, 5 today") so the stale-claim grep can catch regressions
  without erasing history.
- Phase 7 was not executed: the checklist in
  `plans/261226-2134-close-feature-gaps/reports/phase-07-release-checklist.md`
  records the local matrix, the parity gaps (race set, e2e credentials, hugo,
  image smokes) and the steps behind both approval gates. No push, tag or
  production change was made.

## Next steps

- Approve the release gate, then run the matrix on the release host, the
  credential-blanked 3 -> 5 rehearsal, the crash-loop drill and the image smokes
  before tagging `v1.1.0-fork.3`.
- Approve the production gate afterwards; verify with `curl -f` plus
  `jq -e '.schema_version==5'` and keep `saveany.db.pre-v3` as the rollback path.

> Historical work record — not durable authority. Prefer docs/specs/ADRs for current decisions.
