#!/bin/sh
# Prune studio-only trees from a community-bounded checkout.
# Safe for seated product: never touches .zqk/process.
# Usage: prune-community-tree.sh <dest-root>
set -eu

DEST=${1:-}
if [ -z "$DEST" ] || [ ! -d "$DEST" ]; then
  echo "usage: $0 <dest-root>" >&2
  exit 2
fi
DEST=$(CDPATH= cd -P -- "$DEST" && pwd)
HOME_PHYS=""
if [ -n "${HOME:-}" ] && [ -d "${HOME}" ]; then
  HOME_PHYS=$(CDPATH= cd -P -- "${HOME}" && pwd)
fi
if [ "$DEST" = "/" ] || { [ -n "$HOME_PHYS" ] && [ "$DEST" = "$HOME_PHYS" ]; }; then
  echo "REFUSE: refusing to prune protected directory $DEST" >&2
  exit 2
fi

# Do not ship launch / archive docs.
rm -rf "$DEST/docs/launch"
if [ -d "$DEST/docs" ]; then
  find "$DEST/docs" -depth -type d \( -name "archive" -o -name "_archive" \) -exec rm -rf {} + 2>/dev/null || true
fi

# Match prune-community-source-boundary.sh: pkg/agent and pkg/mesh are imported
# by the current public candidate, and generated command builders stay
# synchronized with the command specs shipped in this public candidate.
# The system command sources those builders support stay as well.
# cmd/zqk/main.go and cmd/zqk/app stay because the community Makefile builds
# ./cmd/zqk and the public release payload requires cmd/zqk/main.go.

rm -rf "$DEST/cmd/zqk-community/pkg_cmd/healthchk"

if [ -f "$DEST/cmd/zqk/scheduler/register_studio_scheduler_commands.go" ]; then
  cat >"$DEST/cmd/zqk/scheduler/register_studio_scheduler_commands.go" <<'EOF'
package scheduler

import "github.com/spf13/cobra"

// registerStudioSchedulerCommands is a no-op in the open-core community edition.
func registerStudioSchedulerCommands(_ *cobra.Command) {}
EOF
fi

if [ -f "$DEST/cmd/zqk/system/register_studio_commands.go" ]; then
  cat << 'EOF' > "$DEST/cmd/zqk/system/register_studio_commands.go"
package system

import "github.com/spf13/cobra"

// registerStudioCommands is a no-op in the open-core community edition.
func registerStudioCommands(_ *cobra.Command) {}
EOF
fi

if [ -f "$DEST/.gitignore" ]; then
  GITIGNORE_TMP=$(mktemp "$DEST/.gitignore.XXXXXX")
  trap 'rm -f "$GITIGNORE_TMP"' EXIT
  grep -Ev '^\*-\*\.txt$|^\*test\*\.txt$|^\*_results\.txt$' "$DEST/.gitignore" > "$GITIGNORE_TMP" || true
  chmod 0644 "$GITIGNORE_TMP"
  mv "$GITIGNORE_TMP" "$DEST/.gitignore"
fi
