---
phase: 1
title: "Security & Authorization"
status: pending
priority: P1
effort: "2d"
dependencies: []
---

# Phase 1: Security & Authorization (batch A + P0-3/P0-5)

## Goal

Anchor destructive privileges to an explicit, auditable owner; reject traversal instead of silently rewriting it; bound the JS parser trust boundary; and make S3 defaults consistent.

## Context & evidence

- `/update` (command + callback) has no owner check (`client/bot/handlers/update.go:22,102-134`); `/purge` and `/status` gate on `settings.OwnerChatID` (`purge.go:30`, `status.go:30`).
- The owner is captured as `config.C().GetUsersID()[0]` from an unordered `SELECT` (`settings/owner.go:64-67`, `database/user.go:18-23`, `settings/settings.go:236-250`), persisted forever with no reset — a secondary whitelisted account can win binary replacement (`selfupdate.Update` → restart).
- `/parser install` runs arbitrary JS with unrestricted `ghttp` egress and no integrity trail (`parser.go:31-39`, `parsers/js/api.go:112-137`, `js.go:200-253`).
- `SanitizeRelDirPath` **drops** `..` segments and returns success (`common/utils/dirutil/sanitize.go:53-59`, `sanitize_test.go:18-20`); `/dirs add`, `/rules add`, `/rules preset` and the user-automation API persist raw paths (`dir.go:59`, `rule.go:94,130-134`, `api/user_automation.go:96-97,265`).
- S3 `Validate` rejects an empty endpoint while `pkg/s3/client.go:78-86` implements the AWS default; `region` is never defaulted and empty is used in SigV4 (`client.go:117-125`).

## Files to Create / Modify

- Create: `client/bot/handlers/owner_gate.go`, `client/bot/handlers/owner_gate_test.go`
- Modify: `settings/owner.go`, `settings/settings.go` (`webGroup` + `config.Web` `owner_chat_id`), `api/settings.go` if the group needs explicit exposure, `web/ui/src/i18n/messages/settings.ts` (+ en) and the Web settings form
- Modify: `client/bot/handlers/{update.go,parser.go,dir.go,rule.go}`
- Create: `common/utils/dirutil/traversal.go`, `common/utils/dirutil/traversal_test.go`; modify `rule.go` preset path, `pkg/rule/preset.go`, `api/user_automation.go`
- Modify: `parsers/js/{api.go,js.go}` (egress policy + plugin SHA-256), `parsers/js/api_test.go`
- Modify: `config/storage/s3.go`, `pkg/s3/client.go`, S3 config test; `docs/content/{en,zh}/deployment/configuration/storages.md`; `web/ui/src/storageFields.ts` + i18n
- Modify: `common/i18n/locale/{en,zh-Hans}.yaml`

## Tasks & Steps

1. Owner principal: add `owner_chat_id` to `config.Web`/`webGroup` (`settings/settings.go:54-130`), validated as 0 (unset) or a whitelisted chat id; expose it in the Web settings form and API. `settings.OwnerChatID` becomes: stored `web.owner_chat_id` → persisted `meta.owner_chat_id` → first whitelisted user **ordered by `users.id`**; log the resolved owner once at boot/reload and document that creation order is the fallback, not the designation. Setting a value not in the whitelist fails validation; setting 0 clears the explicit value.
2. `requireOwner(ctx, update)` in `owner_gate.go` returns false and replies one generic "not permitted" message (new en/zh-Hans key) when the sender is not the owner. Apply to `/update` (command + callback) and `/parser install`; the API update route keeps token auth but is covered by phase 3's destructive-route rules.
3. Traversal contract: add `dirutil.ContainsTraversal(path) bool` (any `..` segment, including Windows separators). **Reject** on `/dirs add`, `/rules add`, `/rules preset` base path and both API write endpoints with the existing invalid-path message; keep `SanitizeRelDirPath` for normalization of already-valid paths. Document the reject contract.
4. Parser egress: add a destination policy to `ghttp` that denies loopback, private, link-local and cloud-metadata ranges by default (optional per-plugin host allowlist), and compute/store a SHA-256 of every installed plugin; log installs (owner, hash, source) and surface the hash in the plugin list. Document that an owner-installed parser is trusted code with network egress.
   - Note: the JS runtime is a third-party surface; the policy is a mitigation, not a sandbox.
5. S3: default `Region` to `us-east-1` in `ApplyDefaults`; allow an empty endpoint (client default); keep credentials/bucket/base_path required. UI endpoint not required, region placeholder `us-east-1`; docs mirror it.
6. Tests: owner resolution order (explicit → persisted → first by id), whitelist validation, non-owner denial for both commands; traversal rejection for every write path (including a `..` segment after a valid prefix and Windows separators); `ghttp` denies `169.254.169.254`/`127.0.0.1`/`10.x`; plugin hash persisted; S3 defaults table.

## Verification

```bash
gofmt -l client settings config common parsers api
go build ./... && go vet ./...
go test -count=1 ./client/bot/handlers/... ./settings/... ./config/storage/... ./common/utils/dirutil/... ./parsers/... ./api/...
cd web/ui && node node_modules/vue-tsc/bin/vue-tsc.js --noEmit
```

## Acceptance Criteria

- [x] The owner is an explicit `web.owner_chat_id` when set, logged at boot, and changeable from the console; the first-user fallback is ordered by `users.id` and documented.
- [x] Non-owner `/update` (command + callback) and `/parser install` are refused; the owner path is unchanged; `owner_chat_id` validation rejects non-whitelisted values.
- [x] Every path write rejects `..` (no silent rewrite), verified per entry point including `/rules preset` and the API.
- [x] `ghttp` cannot reach loopback/private/link-local/metadata destinations without an explicit allowlist; every plugin has a persisted SHA-256.
- [x] S3 with empty endpoint and region validates and uploads against an AWS-style endpoint.
- [x] en/zh docs state the owner setting, the JS egress policy, the traversal contract and the S3 defaults.

## Risks & Rollback

- Changing the owner source can move `/update` control from the previously captured account; the boot log names the owner and the setting is reversible. The legacy `meta.owner_chat_id` remains a fallback.
- The egress deny-list can break a legitimate plugin reaching a private endpoint; the per-plugin allowlist is the escape hatch.
- Rejecting traversal may refuse previously accepted (silently rewritten) paths; docs call out the change.
- Rollback: revert the phase commit; the owner setting is additive and defaults to previous behavior.
<!-- Updated: Validation Session 1 — decisions confirmed by red team and validation -->
