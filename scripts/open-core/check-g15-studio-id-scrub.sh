#!/bin/sh
# G15: product Go must not embed live studio kernel IDs (long form).
# Scope: pkg/** and cmd/zqk*/** non-test *.go (product contracts).
# Pattern matches sync-public-candidate.sh scrub (incl. POL-*).
# TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE G15
set -eu
ROOT=${1:-}
if [ -z "$ROOT" ]; then
  ROOT=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
fi
ROOT=$(CDPATH= cd -- "$ROOT" && pwd)
say() { printf '%s\n' "$*"; }

say "# G15 studio-ID scrub (non-test product Go)"
say "root=$ROOT"

set --
for p in pkg cmd/zqk cmd/zqk-community; do
  [ -d "$ROOT/$p" ] && set -- "$@" "$ROOT/$p"
done
[ "$#" -gt 0 ] || { say "FAIL: no product Go trees"; exit 1; }

# Long-form studio CAS IDs only (not symbolic POL-WORKFLOW-VDS product names).
ID_PAT='(BLI|REQ|DEC|PRI|ATK|CRIT|TEST|GOAL|CVS|POL)-[0-9]{13,}-[a-f0-9]{6,}'

HITS=""
STATUS=0
if command -v rg >/dev/null 2>&1; then
  set +e
  HITS=$(rg -n --glob '*.go' --glob '!*_test.go' -e "$ID_PAT" -- "$@")
  STATUS=$?
  set -e
  if [ "$STATUS" -gt 1 ]; then
    say "FAIL: rg execution error (exit $STATUS) during G15 scrub"
    exit "$STATUS"
  fi
else
  set +e
  HITS=$(git -C "$ROOT" grep -n -E "$ID_PAT" -- 'pkg/**.go' 'cmd/zqk/**.go' 'cmd/zqk-community/**.go' ':!*_test.go')
  STATUS=$?
  set -e
  if [ "$STATUS" -gt 1 ]; then
    say "FAIL: git grep execution error (exit $STATUS) during G15 scrub"
    exit "$STATUS"
  fi
fi

if [ -n "$HITS" ]; then
  say "FAIL: studio kernel IDs present in non-test product Go:"
  say "$HITS" | head -40
  count=$(printf '%s\n' "$HITS" | wc -l | tr -d ' ')
  say "(showing up to 40 of $count hits)"
  exit 1
fi
say "G15 STUDIO-ID SCRUB: PASS"
exit 0
