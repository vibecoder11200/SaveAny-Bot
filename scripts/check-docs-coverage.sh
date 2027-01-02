#!/usr/bin/env bash
# Fails when the published docs drift from the code: every API route, bot
# command and error code the build emits must be documented in both locales.
#
# Run from the repository root: bash scripts/check-docs-coverage.sh
set -u

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root" || exit 1

fail=0
report_missing() {
  local what="$1" target="$2"
  shift 2
  for item in "$@"; do
    if ! grep -Fq -- "$item" "$target"; then
      echo "MISSING ($what): $item  (not in $target)"
      fail=1
    fi
  done
}

# --- API routes -------------------------------------------------------------
# Route parameters are compared by shape: a documented `{storage_id}` matches
# the router's `{storage_id}`, and the docs may describe the same route with a
# different parameter name, so every `{...}` becomes `{p}` on both sides.
routes_file="$(mktemp)"
trap 'rm -f "$routes_file"' EXIT
grep -oE 'mux\.HandleFunc\("[A-Z]+ [^"]+"' api/router.go |
  sed -e 's/^mux\.HandleFunc("//' -e 's/"$//' |
  sed -e 's/{[^}]*}/{p}/g' |
  sort -u >"$routes_file"

if [ ! -s "$routes_file" ]; then
  echo "FAIL: no routes extracted from api/router.go"
  exit 1
fi

for locale in en zh; do
  api_doc="docs/content/$locale/usage/api.md"
  if [ ! -f "$api_doc" ]; then
    echo "MISSING: $api_doc"
    fail=1
    continue
  fi
  doc_paths="$(mktemp)"
  grep -oE '`/[a-zA-Z0-9_./{}-]*`' "$api_doc" | tr -d '`' |
    sed -e 's/{[^}]*}/{p}/g' | sort -u >"$doc_paths"
  while read -r route; do
    method="${route%% *}"
    path="${route#* }"
    if ! grep -Fxq -- "$path" "$doc_paths"; then
      echo "MISSING (route): $method $path  (not in $api_doc)"
      fail=1
    fi
  done <"$routes_file"
  rm -f "$doc_paths"
done

# --- Error codes ------------------------------------------------------------
codes_file="$(mktemp)"
trap 'rm -f "$routes_file" "$codes_file"' EXIT
for source in api/*.go; do
  case "$source" in
    *_test.go) continue ;;
  esac
  # WriteError calls may wrap their arguments; take the first lowercase string
  # literal after the call, which is the error code.
  grep -oE 'WriteError\([^)]*"[a-z_]+"' "$source" 2>/dev/null |
    grep -oE '"[a-z_]+"$' | tr -d '"'
done | sort -u >"$codes_file"
grep -l 'WriteFieldErrors(' api/*.go >/dev/null 2>&1 && echo "validation_failed" >>"$codes_file"
sort -u -o "$codes_file" "$codes_file"

if [ ! -s "$codes_file" ]; then
  echo "FAIL: no error codes extracted from api/*.go"
  exit 1
fi

for locale in en zh; do
  api_doc="docs/content/$locale/usage/api.md"
  [ -f "$api_doc" ] || continue
  while read -r code; do
    if ! grep -Fq -- "\`$code\`" "$api_doc"; then
      echo "MISSING (error code): $code  (not in $api_doc)"
      fail=1
    fi
  done <"$codes_file"
done

# --- Bot commands -----------------------------------------------------------
commands_file="$(mktemp)"
trap 'rm -f "$routes_file" "$codes_file" "$commands_file"' EXIT
grep -oE '\{"[a-z]+", i18nk\.BotMsgCmd' client/bot/handlers/register.go |
  sed -e 's/^{"//' -e 's/", i18nk.*//' |
  sort -u >"$commands_file"

if [ ! -s "$commands_file" ]; then
  echo "FAIL: no commands extracted from client/bot/handlers/register.go"
  exit 1
fi

while read -r command; do
  for locale in en zh; do
    index_doc="docs/content/$locale/usage/_index.md"
    if [ ! -f "$index_doc" ] || ! grep -Fq -- "\`/$command\`" "$index_doc"; then
      echo "MISSING (command): /$command  (not in $index_doc)"
      fail=1
    fi
  done
  for locale_file in common/i18n/locale/en.yaml common/i18n/locale/zh-Hans.yaml; do
    if ! grep -Fq -- "/$command -" "$locale_file"; then
      echo "MISSING (help text): /$command  (not in $locale_file)"
      fail=1
    fi
  done
done <"$commands_file"

# --- Stale claims -----------------------------------------------------------
# Both doc trees are scanned: the site renders docs/content, and docs/fork is
# the fork's own operator documentation, so a claim the code contradicts must
# not survive in either.
stale_paths=(docs/content docs/fork)
stale_patterns=(
  'schema_version: [34]'
  'before any download'
  '/api/v1/update\b'
  'captured once at first boot'
  'the v0 schema is not migrated'
)
for pattern in "${stale_patterns[@]}"; do
  if grep -rnE -- "$pattern" "${stale_paths[@]}" >/dev/null 2>&1; then
    echo "STALE CLAIM: $pattern"
    grep -rnE -- "$pattern" "${stale_paths[@]}" | head -5
    fail=1
  fi
done

if [ "$fail" -ne 0 ]; then
  echo "docs coverage: FAILED"
  exit 1
fi
echo "docs coverage: OK"
