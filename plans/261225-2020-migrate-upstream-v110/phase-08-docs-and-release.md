---
title: "Phase 8: Docs & Release"
status: todo
phase: 8
priority: P2
effort: "6h"
dependencies: [phase-06-test-matrix-and-windows, phase-07-production-db-rehearsal]
---

# Phase 8: Docs & Release

## Overview

After the production rehearsal passes, merge `migrate/upstream-v1.1.0` into `main`, update the fork and upstream-facing docs for the fork's v1.1.0 behavior, tag `v1.1.0-fork.1`, build UI-embedded binaries, and build/verify the main, micro, and pico images. Push, publish, and tag only on the user's explicit go-ahead.

## Key Insights

- Upstream docs say `schema_version: 2` and do not mention the fork; the fork returns 3 and keeps its dedup/watch/ops behavior. Update `docs/content/en/usage/api.md` and `docs/content/zh/usage/api.md` to 3 with a fork note.
- Upstream added merge-forward docs (`docs/content/*/usage/config.md`) and web-upload docs (`docs/content/*/usage/api.md`, `usage/config.md`); keep them, but add the fork divergence: merge-forward is interactive-only; watch batching is unchanged.
- The fork's README banner lists fork features; add merge-forward (interactive), web upload, and the schema-3 note.
- Tagging and pushing to the fork repo triggers `.github/workflows/build-release.yml` (binaries) and the Docker workflow; the fork's `config.GitRepo` is `vibecoder11200/SaveAny-Bot`. Verify the workflow targets the fork and that selfupdate asset names match; if Actions is not the chosen path, build locally.
- `config.Version` is ldflags-injected; `config.Docker=true` marks Docker builds for the update endpoint.
- The main `Dockerfile` builds `web/ui` and installs ffmpeg/yt-dlp; `Dockerfile.micro`/`Dockerfile.pico` deliberately ship no UI and no tools. The web-upload API works in all three, but staging requires a writable `Temp.BasePath`.
- The UI build output is `web/dist` (untracked); the binary/image must be built after `pnpm run build`.

## Files to Create / Modify

- Modify: `docs/content/en/usage/api.md`, `docs/content/zh/usage/api.md` (schema 3, upload fork note)
- Modify: `docs/content/en/usage/config.md`, `docs/content/zh/usage/config.md` (merge-forward fork note)
- Modify: `docs/fork/watch.md` (interactive-only merge-forward note), `docs/fork/dedup.md` (upload/dedup-off note), `docs/fork/ops.md` (schema 3, upload task)
- Modify: `docs/fork/migration-v0-to-v1.md` (Phase 7 content)
- Create: `docs/fork/merge-forward.md`, `docs/fork/web-upload.md`
- Modify: `README.md` fork section (and `README_zh.md` fork section if it mirrors the feature list)
- Create: `docs/fork/cutover-v1.1.0.md` (copy→switch runbook, verification, rollback)
- Modify: `.github/workflows/build-release.yml` (fork tags must publish as non-prerelease for selfupdate)
- Modify: `.github/workflows/build-docker.yml` (`IMAGE_NAME` currently `krau/saveany-bot`; point it at `vibecoder11200/saveany-bot` or disable the job in favor of the manual image build)
- Modify: `.github/workflows/promote-docker.yml` (`REPO` hardcodes `ghcr.io/krau/saveany-bot`; fix for future promotions)
- Release artifacts: `v1.1.0-fork.1` tag, binaries, `ghcr.io/vibecoder11200/saveany-bot` images (main/micro/pico)

## Tasks & Steps

1. **Docs:**
   - Add `docs/fork/merge-forward.md`: toggle (`/config`, web Users, API), window semantics, rules `IS-ALBUM`/`NEW-FOR-ALBUM`, dedup/SkipLarge behavior, single-file window, and the explicit "watch is not affected" note.
   - Add `docs/fork/web-upload.md`: endpoint, query params, size limit, auth/CSRF, staging/cleanup, resume, Telegram `skip_large` failure, UI path.
   - Update `docs/fork/watch.md` with the merge-forward deferral; update `docs/fork/dedup.md` (API uploads have no user scope, no dedup rows; storage ledger only), `docs/fork/ops.md` (schema 3, upload task visible in `/tasks`).
   - Update upstream en/zh docs: schema 3, upload task/fork note, merge-forward interactive-only, yt-dlp path/cookies, storage upload timeouts.
   - Update README fork feature list and version.
   - Write `docs/fork/cutover-v1.1.0.md`: stop bot, back up DB + WAL/SHM, copy to a new data dir, run the new binary on the copy, verify (`/api/v1/meta` schema 3, `/status`, dedup repeat, web upload, merge-forward smoke, watch catch-up), switch the service, keep the old dir for rollback, rollback steps. This is the production runbook for the copy→switch decision.
   - Run the docs link check (Hugo build or `rg` for broken relative links); the docs site is Hugo (`docs/hugo.toml`).
2. **Pre-release validation:**
   - Confirm Phase 7 rehearsal passed and the working tree is clean.
   - Run `go build ./...`, `go vet ./...`, and the targeted tests one last time before the release commit.
3. **Merge to main (user-gated):**
   - Ask the user to approve the merge; then `git switch main && git merge --no-ff migrate/upstream-v1.1.0`.
   - Do not push yet.
4. **Build UI and binaries:**
   ```bash
   pnpm --dir web/ui install --frozen-lockfile
   pnpm --dir web/ui run build
   CGO_ENABLED=0 go build -trimpath \
     -ldflags "-s -w \
       -X 'github.com/krau/SaveAny-Bot/config.Version=1.1.0-fork.1' \
       -X 'github.com/krau/SaveAny-Bot/config.GitCommit=<sha>' \
       -X 'github.com/krau/SaveAny-Bot/config.BuildTime=<utc>' \
       -X 'github.com/krau/SaveAny-Bot/config.Docker=true'" \
     -o dist/saveany-bot .
   ```
   Verify `dist/saveany-bot` reports the version and embeds the UI (`/` serves the console).
5. **Docker images:**
   ```bash
   docker build -t ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.1 .
   docker build -f Dockerfile.micro -t ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.1-micro .
   docker build -f Dockerfile.pico  -t ghcr.io/vibecoder11200/saveany-bot:1.1.0-fork.1-pico .
   ```
   Run each with a temp data dir and a writable `/tmp` (pico needs a mounted temp):
   - main: UI at `/`, `GET /api/v1/meta` version/schema, `ffmpeg -version`, `yt-dlp --version`.
   - micro/pico: `GET /api/v1/meta`, web-upload to local storage (staging writable), no UI route.
   - Toggle merge-forward via API; upload a file; check cleanup.
6. **Release workflows:** `ghselfupdate.DetectLatest` skips releases whose GitHub `prerelease` flag is true. `build-release.yml:29` marks any tag containing `-` as prerelease, which would make `v1.1.0-fork.1` invisible to the updater. Change it to `prerelease: ${{ !contains(github.ref_name, '-fork') && contains(github.ref_name, '-') }}`; keep upstream pre-release semantics for non-fork tags. Also fix `build-docker.yml`'s `IMAGE_NAME: krau/saveany-bot` (it would push to the upstream registry and fail/impersonate) and `promote-docker.yml`'s hardcoded `REPO`. Verify `semver.Parse("1.1.0-fork.1")` succeeds (it is valid semver).
7. **Tag + Actions push (user chose Actions):**
   - `git tag -a v1.1.0-fork.1 -m "Fork release: upstream v1.1.0 merge"`.
   - After explicit user approval, push the commit and tag. Watch `build-release` (binaries attached to the fork release) and `build-docker` (main image to the fork's `ghcr.io` package). Verify the release is NOT marked prerelease and the assets exist.
   - If the Docker workflow cannot authenticate to the fork package (token/permission), fall back to local builds and push the three images manually; record the failure and the workaround.
   - Confirm `web.max_upload_size_mb` is 4096 in the shipped config/docs.
8. **Post-release check:** after publishing, `GET /api/v1/update` on the new binary reports the fork repo's latest release (not `no_release`), and the version parses with `semver.Parse`. If the release endpoint still reports `no_release`, the GitHub release is still marked prerelease; fix it before announcing. Update `docs/fork` release notes.
9. Record the release artifacts (image digests, binary hashes, tag SHA) in `reports/` for Phase 9.

## Todo

- [ ] Write merge-forward + web-upload fork docs
- [ ] Update watch/dedup/ops/migration docs
- [ ] Update upstream en/zh docs for schema 3 + fork notes
- [ ] Update README fork section
- [ ] Docs link/build check
- [ ] Final build/vet/tests before release
- [ ] User approval; merge to main
- [ ] Build UI + binary; verify version/UI
- [ ] Build main/micro/pico images; verify each
- [ ] Create tag; push on approval; verify assets
- [ ] Selfupdate/version check
- [ ] Record artifacts

## Verification

- Docs: `hugo --source docs` builds, or a link check confirms no broken relative links; schema appears as 3 in en/zh API docs.
- Cutover runbook exists and matches the Phase 7 rehearsal commands; rollback documented.
- Binary: `GET /api/v1/meta` reports `1.1.0-fork.1` (or the binary's version output); UI loads.
- Images: each starts, `GET /api/v1/meta` works; main has ffmpeg/yt-dlp; micro/pico expose the API and accept an upload with a writable temp.
- `GET /api/v1/update` reports the fork release (non-prerelease) after publishing.
- Tag exists locally; push only with approval.

## Risks

- **Release workflow mismatch:** upstream's workflow publishes to `github.repository` (the fork) but the Docker workflow may use a hardcoded `ghcr.io/krau` repo. Verify `promote-docker.yml` before relying on it; otherwise publish images manually.
- **Pico temp:** scratch image has no `/tmp` unless created; web uploads need a mounted writable `Temp.BasePath`. Document/verify.
- **Tag semantics:** `1.1.0-fork.1` is a semver prerelease string. The GitHub release must NOT be marked prerelease, or `ghselfupdate` skips it. The workflow override above is mandatory; verify with `/api/v1/update` after publishing.
- **Docker workflow registry:** both `build-docker.yml` and `promote-docker.yml` hardcode the upstream repo. Fix `IMAGE_NAME`/`REPO` to the fork before pushing the tag; otherwise the workflow fails or publishes to a registry the fork does not own.
- **Actions permissions:** `GITHUB_TOKEN` may lack `packages:write` for a fork package; if the Docker job fails, fall back to a PAT-authenticated local push and record it.
- **Cutover drift:** the runbook must use the exact Phase 7 service commands/config diff; a copy without the config changes is not the same instance.
- **Main merge timing:** merging before the production rehearsal is forbidden; Phase 7 gates this phase.

## Success Criteria

- Docs describe the fork's v1.1.0 behavior consistently in en/zh and `docs/fork/`.
- `main` contains the merge commit; `v1.1.0-fork.1` exists.
- Binary and all three images build and pass smoke tests.
- `v1.1.0-fork.1` publishes as a non-prerelease release via Actions; `/api/v1/update` sees it.
- Binary assets and images target the fork repo/registry, not upstream.
- Cutover runbook exists and matches the rehearsal.
- Push/publish performed only with user approval.
