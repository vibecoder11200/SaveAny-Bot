---
title: "Phase 5: Upstream Fix Verification"
status: todo
phase: 5
priority: P1
effort: "5h"
dependencies: [phase-01-start]
---

# Phase 5: Upstream Fix Verification

## Overview

Verify that the upstream fixes and dependency bumps merged in Phase 1 compose with the fork's code, rather than assuming an auto-merge is behavior-preserving. Cover parser fallback + plugin POST, yt-dlp executable/cookies, storage timeouts/escaping/hardlink/sidecar, API auth/update hardening, bot error handling, and the gotd/moejs/go-ytdlp upgrades.

## Key Insights

- `parsers.ParseWithContext` now tries every matching parser and returns the first success; `api/factory.go` and `client/bot/handlers/parse.go` use it. `pkg/parser.NamedParser` is embedded by `ConfigurableParser`; JS parsers add `Name()`. `parsers/js/api.go` adds `postJSON`.
- yt-dlp `NewCommand(cfg)` applies `Path` (`SetExecutable`) and `CookiesFile` (`Cookies`) to both downloads (`core/tasks/ytdlp/execute.go`) and metadata (`api/media.go`). The fork's proxy failover (`RunWithProxyFailover`) must still wrap the command.
- `storage/webdav/client.go` now escapes paths via `url.URL{Path: remotePath}.EscapedPath()` + `JoinPath`, and uses a separate upload HTTP client for PUT; `storage/alist` has a configurable upload response-header timeout. `storage/local` publishes via `storagetypes.Publish` and falls back to rename when hard links are unsupported. `storage/storage.go` sets `ctxkey.ContentLength` for metadata sidecars.
- `api/auth.go` rate-limits token login by remote host and sets `Secure` on the logout cookie; `api/update.go` reports latest release details for Docker builds via `detectLatestRelease`; `client/bot/bot.go` alerts on unhandled callback errors; `client/middleware/recovery` stops retrying local encoding failures; `client/bot/handlers/dir.go` handles empty menus.
- Dependency jumps: gotd/td `0.163→0.180`, go-ytdlp `1.3.5→1.6.1`, moejs `0.1→0.1.1`, go-github `v30→v90`, ghselfupdate `1.0.1→1.0.2`, ncruces `0.35→0.39`. The trial merge compiled and passed tests, but real Telegram behavior and yt-dlp execution are not covered by unit tests.

## Files to Create / Modify

- Verify: `parsers/parser.go`, `parsers/js/{js,api}.go`, `pkg/parser/parser.go`, `api/factory.go`, `client/bot/handlers/parse.go`
- Verify: `config/ytdlp.go`, `core/tasks/ytdlp/{command,execute}.go`, `api/media.go`
- Verify: `storage/webdav/{client,webdav}.go`, `config/storage/webdav.go`, `storage/alist/{alist,utils}.go`, `config/storage/alist.go`, `storage/local/local.go`, `storage/storage.go`
- Verify: `api/auth.go`, `api/update.go`, `client/bot/bot.go`, `client/middleware/recovery/recovery.go`, `client/bot/handlers/dir.go`, `client/relay/download.go`
- Modify only if a conflict/bug is found in the above; otherwise tests only

## Tasks & Steps

1. **Parser fallback:**
   - Run `parsers` tests; add a fork test where two parsers match a URL and the first fails, asserting the second succeeds.
   - Verify `api/factory.go` maps `ErrNoParserFound` to a clear error and no longer instantiates a single parser.
   - Verify JS `Name()` fallback (`js-parser`) and `postJSON` error shape; keep the plugin README example consistent.
2. **yt-dlp:**
   - Verify `buildDownloadCommand` uses `NewCommand(cfg)` and still applies proxy failover, filename template, recode, max height, restrict filenames, format.
   - Verify `api/media.go` uses `ytdlptask.NewCommand(config.C().Ytdlp)` for metadata.
   - Add a test with `Path` and `CookiesFile` set: compiled command contains `--cookies` and the executable path; empty settings do not add flags.
3. **Storage:**
   - WebDAV: run `client_test.go` + `timeout_test.go`; verify base paths with spaces/unicode (`%20`) and nested collections; upload client timeout 0 disables.
   - AList: timeout config validation; `getHTTPClient(metadata 30s)` vs upload client.
   - Local: hardlink fallback tests (unsupported link + existing target no-overwrite); `Publish` honors cancellation; ctx-aware copy aborts.
   - Sidecar: `WriteMetadataSidecar` sets `ContentLength` to `len(data)`; Telegram sidecar path still consumes metadata.
4. **API/bot (inspect now; run at the Phase 6 join):**
   - Auth tests: token login rate limit returns 429 after the limiter trips; logout cookie `Secure` matches `web.secure_cookie`.
   - Update test: Docker build (`config.Docker=true`) reports `reason_code=docker` and still returns latest release details when available.
   - Bot test: unhandled callback error alerts the user; restart signal still handled.
   - Recovery test: `encode payload:` / `encode inner message:` errors are not retried.
   - Dir test: empty directory menu edits with an empty inline markup, not a typed-nil.
5. **Dependencies:**
   - Run only the package-scoped tests for files this phase owns; do NOT run `go test ./...` inside the parallel group (the join gate is Phase 6). API/bot tests that overlap Phases 3–4 run at the join.
   - `go mod tidy`; confirm `tool github.com/abice/go-enum` and `golang.org/x/sys` direct; `go.sum` consistent.
   - Check gotd `v0.180` against the fork's `storage/telegram` and `client/relay` usages: `message.RequestBuilder` methods, `ChannelsDeleteMessages`, `Uploader`, `Media/Album` signatures.
   - Check go-ytdlp `1.6.1` API used by `command.go`/`execute.go`; check moejs `0.1.1` API used by `parsers/js`.
6. Record any upstream behavior change that affects the fork's docs (new config keys, schema, API task type) for Phase 8.

## Todo

- [ ] Parser fallback + JS Name/postJSON verified with tests
- [ ] yt-dlp path/cookies + proxy failover verified
- [ ] WebDAV escaping/timeout verified
- [ ] AList timeout verified
- [ ] Local hardlink/Publish verified
- [ ] Sidecar content length verified
- [ ] Auth rate limit/logout cookie verified
- [ ] Update Docker detection verified
- [ ] Bot callback/recovery/dir fixes verified
- [ ] Dependency APIs audited; go mod tidy clean
- [ ] Package-scoped tests for owned areas

## Verification

```bash
go test ./parsers/... ./core/tasks/ytdlp/... ./storage/... ./client/middleware/recovery/...
go mod tidy && git diff --exit-code go.mod go.sum
```

API/auth/update and bot-handler tests that touch Phase 3/4 files are deferred to Phase 6 to keep the parallel group attributable.

- Each area's upstream tests pass unchanged (except fork-signature adaptations already made in Phase 2).
- No fork behavior regression in proxy failover, filename templates, storage paths, or auth.

## Risks

- **Dependency API drift** (gotd 0.180) can surface only against a real Telegram client; unit/e2e fake coverage is the limit. Do a manual smoke in Phase 8's release image with a test bot.
- **yt-dlp executable path** is environment-specific; an absolute Windows path with spaces must be quoted by the library. Test the compiled command, not a live download.
- **WebDAV escaping** can change existing remote paths; verify a path with spaces and a nested dir, and document the behavior for users.
- **Auth rate limit** is per remote host; behind a reverse proxy all users may share the proxy IP. Upstream behavior; document it.
- **Parallel test scope:** a failure in `api`/`client/bot` during this phase could come from Phase 3/4 edits, not upstream. Run those at the join (Phase 6), not here.

## Success Criteria

- All listed upstream fixes have evidence (test or inspection) that they work with the fork's code.
- Dependency upgrades compile and pass the owned-package tests; the full suite runs at the Phase 6 join.
- `go mod tidy` is a no-op after the merge.
