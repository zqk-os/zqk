#!/bin/sh
# Full-tree scan: enforce AST hygiene for path joins, file permissions, and duplicate literals.
set -eu

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
cd "$REPO_ROOT" || exit 1

# Filter legacy flags not recognized by zqk-vet while preserving argument boundaries
first=1
for arg in "$@"; do
  if [ "$first" -eq 1 ]; then
    set --
    first=0
  fi
  case "$arg" in
    --no-dups|-no-dups)
      ;;
    *)
      set -- "$@" "$arg"
      ;;
  esac
done

if [ -x "./bin/zqk-vet" ]; then
  exec ./bin/zqk-vet --suite hygiene "$@"
fi

exec go run ./cmd/zqk-vet --suite hygiene "$@"
