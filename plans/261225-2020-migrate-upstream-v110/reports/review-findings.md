# Phase 9 review findings ledger

Four parallel lenses over `git diff upstream/main..HEAD` (HEAD `80e3cc3` at review time),
plus the upstream side of the deliberately resolved files. Every finding below carried
`path:line` evidence at review time.

| # | Sev | Lens | Finding | Proposed |
|---|-----|------|---------|----------|
| C1 | Critical | FailureMode | Watch catch-up compares each message against a live-mutating DB cursor; one live post during catch-up skips the whole offline backlog silently (`client/bot/handlers/watch_catchup.go:263`) | Fix: bound the overlap guard to live-observed message IDs instead of the cursor |
| H1 | High | Security | Login limiter is an unbounded per-IP map, bcrypt runs after the throttle, no global cap; proxy deployments share one bucket (lockout) and IPv6 rotation bypasses it (`api/auth.go:59-72,143-181`) | Fix: bounded map, global bucket, bcrypt concurrency cap, proxy-aware client key |
| H2 | High | Scope | README/docker-compose still install the upstream image; `-fork` tags never publish `latest`/`1.1` (`README.md:80,91`, `docker-compose.yml:3`, `.github/workflows/build-docker.yml:140-148`) | Fix: fork registry + `-fork` channel tags |
| H3 | High | Scope | Cutover "upgrade the copy" command omits `--data-dir`, can migrate the live DB (`docs/fork/cutover-v1.1.0.md:50`) | Fix doc |
| H4 | High | Scope | Cutover evidence targets `data.db`, silently checking an empty DB (`docs/fork/cutover-v1.1.0.md:24`) | Fix doc → `saveany.db` |
| H5 | High | FailureMode/Assumption | `ErrQueueClosed` record retention + pinned (not advanced) cursor ⇒ resume and catch-up both enqueue the same watch file; for uploads the payload is already deleted, leaving a phantom failed task (`core/core.go:234`, `client/bot/handlers/watch.go:653`, `api/uploads.go:101`, `core/resume/resume.go:113`) | Needs decision: reverse retention (delete record) vs keep + mark covered |
| H6 | High | Assumption | Web-upload staging has no reclaimer; a crash between staging and record creation, and the `Queued→Running` transition-error path, leak up to `max_upload_size_mb` (`common/upload/staging.go:52`, `api/uploads.go:97`, `core/lifecycle.go:36-39`) | Fix: staging sweeper + transition-error cleanup |
| M1 | Medium | Security | Webhook SSRF: `X-Webhook-URL`/task webhook POSTed without scheme/host validation, redirects followed (`api/uploads.go:152`, `api/webhook.go:13,52`) | Fix: http(s) only, no redirects, dial-time private-range guard |
| M2 | Medium | Security | Configured API token logged in the Web UI URL and accepted via GET query (`web/server.go:54`, `api/auth.go:151-158`) | Fix: log token URL only for generated tokens |
| M3 | Medium | Security | yt-dlp custom-flag denylist misses `--print-to-file` etc. → arbitrary file write (`core/tasks/ytdlp/output.go:17-39`) | Fix: extend denylist (allowlist deferred) |
| M4 | Medium | Security | Staging falls back to shared `os.TempDir()`; `MkdirAll` trusts pre-existing dirs (`common/upload/staging.go:14-24`) | Fix: fail closed without `temp.base_path` |
| M5 | Medium | FailureMode | Failed/partial tgfile tasks never clean relay message/cache (terminal, never resumed) (`core/lifecycle.go:112-114,236`) | Fix: clean all terminal tgfile tasks |
| M6 | Medium | FailureMode | Hash-dedup skip leaves the full downloaded payload on disk (`core/tasks/tfile/execute.go:116`, `core/tasks/batchtfile/execute.go:350-358`) | Fix: remove cache on dedup skip |
| M7 | Medium | FailureMode | Merge-forward collapses per-file rule storage to the first file's storage (`client/bot/handlers/utils/shortcut/tftask.go:291-308`) | Fix: group the merged bucket by storage |
| M8 | Medium | FailureMode | Relay sidecar deleted before the Telegram delete can fail (`client/relay/state.go:97-107`) | Fix: delete message first, then sidecar |
| M9 | Medium | FailureMode | Resume bitmap marks blocks durable before data pages are fsynced → silent zero-holes (`common/tdler/resume.go:193-210,488`) | Defer: needs a file-sync design change |
| M10 | Medium | Scope | `Dockerfile.pico` cannot boot on a fresh volume; micro/pico built/boot-tested nowhere (`Dockerfile.pico:47-51`) | Fixed: /data ownership + writable WORKDIR; images built and boot-tested |
| M11 | Medium | Scope | `README_zh.md` fork note lacks merge-forward, web upload, schema 3, cutover (`README_zh.md:20-24`) | Fix doc |
| M12 | Medium | Scope | Production DB upgrade not rehearsed on the real copy (`reports/phase-07-db-rehearsal.md:77`) | External input: production copy |
| M13 | Medium | Scope | Adoption test never asserts the upstream full watch index was dropped (`database/migration_test.go:366-369`) | Fix test |
| M14 | Medium | Assumption | Migration tests skip on any open error; EnsureForkSchema no-op is unasserted (`database/migration_test.go:17-24,388-394`) | Fix test |
| L1 | Low | Security | No staging reclaimer while unfinished tasks exist (`cmd/run.go:46-50`) | Covered by H6 sweeper |
| L2 | Low | Security | Local publish no-replace TOCTOU on hardlink-less filesystems (`storage/local/local.go:168-198`) | Defer |
| L3 | Low | Security | `ffprobe` gets an arbitrary URL/path (`api/media.go:154`) | Fix: scheme allowlist |
| L4 | Low | Assumption | Windows separators leak into persisted task paths (`storage/local/local.go:55,147`) | Defer (data-contract note) |
| L5 | Low | Assumption | `deleteTask` cleanup uses the request context (`api/tasks.go:262-266`) | Fix: WithoutCancel |
| L6 | Low | Scope | merge-forward doc says PATCH, route is PUT (`docs/fork/merge-forward.md:10`) | Fix doc |
| L7 | Low | Scope | `ErrSkippedLarge` lives in `resend.go`; CLI exit behavior undocumented (`pkg/storagetypes/resend.go:14`) | Fix: move + doc |
| L8 | Low | FailureMode | `watchMediaGroupMgr` never removes empty `deadlines` maps (`client/bot/handlers/watch.go:446-470`) | Fix |
| L9 | Low | FailureMode | Catch-up `FlushChat` also flushes live, still-accumulating albums (`client/bot/handlers/watch_catchup.go:290`) | Defer or tag backfill buffers |

Statuses are updated after adjudication. Release artifacts (built during Phase 8 smoke):
`saveany-bot.exe` 1.1.0-fork.1 (UI + schema 3 verified), main image (ffmpeg/yt-dlp + UI),
micro and pico images (API + web upload verified on a fresh named volume).

## Adjudication (user-approved 2026-12-26)

Scope chosen: **fix Critical + all High + cheap Mediums**, defer the rest with rationale.
Retention decision (H5): **reverse the fork divergence — delete the record on
queue-closed**, because the watch cursor only advances on resolution (catch-up
re-fetches) and upload staging is already gone when the enqueue report fails.

| # | Disposition | Evidence after fix |
|---|-------------|--------------------|
| C1 | Fixed | `client/bot/handlers/watch_seen.go` claims exact message IDs; `watch_catchup.go` never compares backfill to the live cursor. `TestBackfillBelowLiveCursorIsNotSkipped`, `TestWatchLiveSeenClaimsAreExact`. |
| H1 | Fixed | Bounded per-client map + global bucket + bcrypt slot cap + proxy-aware client key (`api/auth.go`). `TestLoginLimiterGlobalCap`, `TestLoginClientKeyHonorsForwardedForBehindPrivatePeer`; token-rate-limit test still passes. |
| H2 | Fixed | README/README_zh/compose/docs use the fork registry; `-fork` tags publish `latest`/`1.1` (`build-docker.yml`). |
| H3 | Fixed | Cutover upgrade command passes `--data-dir "$DATA_DIR.v1.1.0-new"`. |
| H4 | Fixed | Cutover SQL targets `saveany.db`. |
| H5 | Fixed (reversal) | `AddTaskWithSource` deletes the record on queue-closed; `TestAddTaskWithSourceDropsRecordWhenQueueClosed`. Watch re-fetch is covered by the cursor design; upload staging is removed by the handler. |
| H6 | Fixed | Hourly staging sweeper with a 1h orphan age (`app/cleanup.go`), transition-error cleanup in `runTask`. `TestCleanupStagingSweepsOrphans`. |
| M1 | Fixed | Webhook URL validation (http/https), no redirects, dial-time loopback/private/link-local/multicast block (`api/webhook.go`). `TestValidateWebhookURL`, `TestForbiddenWebhookIP`. |
| M2 | Fixed | Token URL logged only for generated tokens (`web.Server.LogToken`). |
| M3 | Fixed | `--print-to-file`, `--download-archive`, `--write-link`, `--write-annotations`, `--ffmpeg-location` denied. |
| M4 | Fixed | Blank `temp.base_path` fails staging instead of falling back to the shared temp dir; test added. |
| M5 | Fixed | Every terminal status runs the artifact cleanup; failed-task cleaner test added. |
| M6 | Fixed | Dedup-rejected downloads remove payload/part/resume (`tdler.CleanupDedupedCache`); unit test added. |
| M7 | Fixed | Merged buckets group by resolved storage; each element keeps its own storage. |
| M8 | Fixed | Relay sidecar survives a failed message delete; removed only after success (or keep-messages). |
| M10 | Fixed | `.dockerignore` keeps `web/dist/.gitkeep`, `.gitattributes` forces LF entrypoints, pico seeds `/data` for 65534, micro/pico work from `/data`; all three images built and smoke-tested. |
| M11 | Fixed | README_zh includes merge-forward, web upload, schema 3 and the cutover link. |
| M13 | Fixed | Adoption test asserts the upstream full watch index is gone and the partial index exists. |
| M14 | Fixed | Migration tests no longer skip on open errors; `forkSchemaMissing` is asserted false after repair. |
| L1 | Covered by H6 | Staging sweeper runs hourly and at boot. |
| L3 | Fixed | `validateProbeURL` confines media metadata to http(s); test added. |
| L5 | Fixed | `deleteTask` cleans with `context.WithoutCancel`. |
| L6 | Fixed | merge-forward doc uses PUT. |
| L7 | Fixed | `ErrSkippedLarge` moved next to `ErrUploadSkipped`; CLI exit behavior documented en/zh. |
| L8 | Fixed | Empty per-chat `deadlines` maps are dropped. |
| M9 | Fixed | `markAndSave`/`flush` sync the data file before persisting the bitmap; `TestBitmapRequiresDataSyncBeforeMarking` proves a failed sync leaves every block missing (re-downloaded), never marked complete. |
| M12 | External | Production DB copy was not on this machine; the upgrader must repeat the rehearsal on the real copy before cutover (hard precondition). |
| L2 | Fixed | 64-way striped mutex serialises the `Lstat`+`Rename` fallback per destination; `TestPublishNoReplaceSerializesFallback` forces the race with a barrier and asserts one winner + one `ErrAlreadyExists`. |
| L4 | Fixed | Local storage returns `filepath.ToSlash(clean)`; persisted task/ledger paths now use the repository's slash convention. `TestLocalSaveReturnsSlashPath` (Windows-aware). |
| L9 | Fixed | Buffers record whether any member came from backfill; `FlushChat` flushes only those. `TestFlushChatOnlyFlushesCatchUpBuffers` covers live-only, backfill-only and mixed buffers. |

## Post-release follow-up (fork.2 candidate)

The four findings above (M9, L2, L4, L9) were fixed on `main` after
`v1.1.0-fork.1` was tagged; the published release does **not** include them.
A `v1.1.0-fork.2` tag from the current `main` would carry the fixes.
