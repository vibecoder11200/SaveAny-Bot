---
title: "Plan: close feature gaps (audit A-F)"
date: 2026-12-27
summary: "Hard-mode plan for hardening, task ownership, storage capabilities and docs"
---

# Plan: close feature gaps (audit A-F)

## Context
The v1.1.0-fork.2 audit (feature-gap-audit.md) found P0/P1 defects and 50 undocumented routes. The user requested batches A–F planned in hard mode.

## Work
- Scaffolded plans/261226-2134-close-feature-gaps with 7 phases via `ak plan`.
- Two scouts produced implementation contracts: task ownership (users.id, queue/record fields, retry/resume) and storage capabilities (optional interfaces, conflict naming, per-backend native APIs).
- Four red-team reviewers found 4 Critical / 8 High / 3 Medium; all applied. Key corrections: explicit owner setting (ids[0] was unordered), owner_user_id separate from dedup scope, automatic pre-migration snapshot (schema bumps are irreversible), Telegram album media groups (per-path delete must never hit siblings), progress/batch signature call-site inventory (5 sites, upload preference), traversal reject contract, destructive-API token/audit, rehearsal with blanked credentials.
- Validation confirmed: first-user owner fallback, refuse watch without userbot, explicit token for destructive routes, per-item album delete.

## Evidence
Plan: plans/261226-2134-close-feature-gaps/plan.md (7 phases, 55 tasks, Validation Log, Red Team Review).
Next: /ak-cook plans/261226-2134-close-feature-gaps/plan.md (approval required before tag/deploy).

> Historical work record — not durable authority. Prefer docs/specs/ADRs for current decisions.
