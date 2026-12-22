#!/bin/sh
# Apply the shared post-copy source boundary to every community export path.
set -eu

ROOT=${1:-}
if [ -z "$ROOT" ] || [ ! -d "$ROOT" ]; then
	echo "usage: $0 <community-root>" >&2
	exit 2
fi
ROOT=$(CDPATH= cd -P -- "$ROOT" && pwd)
HOME_PHYS=""
if [ -n "${HOME:-}" ] && [ -d "${HOME}" ]; then
	HOME_PHYS=$(CDPATH= cd -P -- "${HOME}" && pwd)
fi
if [ "$ROOT" = "/" ] || { [ -n "$HOME_PHYS" ] && [ "$ROOT" = "$HOME_PHYS" ]; }; then
	echo "REFUSE: refusing to prune protected directory $ROOT" >&2
	exit 2
fi

# pkg/agent and pkg/mesh are imported by the current public candidate
# (cmd/zqk/validate/agent.go and scheduler tests), so they stay in the export.
rm -rf "$ROOT/docs/launch"
if [ -d "$ROOT/docs" ]; then
	find "$ROOT/docs" -depth -type d \( -name archive -o -name _archive \) -exec rm -rf {} + 2>/dev/null || true
fi

rm -rf "$ROOT/cmd/zqk-community/pkg_cmd/healthchk"
rm -f "$ROOT/cmd/zqk-community/app/join.go" \
	"$ROOT/pkg/brand/apply.go" \
	"$ROOT/pkg/brand/apply_test.go" \
	"$ROOT/pkg/brand/project_config.go" \
	"$ROOT/pkg/brand/project_config_test.go"

# Include Helm tests only after the community distribution has a dest-owned
# design and public chart assets.
rm -f "$ROOT/pkg/community/container_helm_test.go"

# Generated command builders and the system command sources they support stay
# synchronized with the command specs shipped in this public candidate.

if [ -f "$ROOT/cmd/zqk/scheduler/register_studio_scheduler_commands.go" ]; then
	cat >"$ROOT/cmd/zqk/scheduler/register_studio_scheduler_commands.go" <<'EOF'
package scheduler

import "github.com/spf13/cobra"

// registerStudioSchedulerCommands is a no-op in the open-core community edition.
func registerStudioSchedulerCommands(_ *cobra.Command) {}
EOF
fi

if [ -f "$ROOT/cmd/zqk/system/register_studio_commands.go" ]; then
	cat >"$ROOT/cmd/zqk/system/register_studio_commands.go" <<'EOF'
package system

import "github.com/spf13/cobra"

// registerStudioCommands is a no-op in the open-core community edition.
func registerStudioCommands(_ *cobra.Command) {}
EOF
fi

if [ -f "$ROOT/.gitignore" ]; then
	{ grep -Ev '^\*-\*\.txt$|^\*test\*\.txt$|^\*_results\.txt$' "$ROOT/.gitignore" || true; } >"$ROOT/.gitignore.tmp"
	mv "$ROOT/.gitignore.tmp" "$ROOT/.gitignore"
	grep -Fqx '.zcom/' "$ROOT/.gitignore" || printf '%s\n' '.zcom/' >>"$ROOT/.gitignore"
	grep -Fqx 'config/zqk-local.yaml' "$ROOT/.gitignore" || printf '%s\n' 'config/zqk-local.yaml' >>"$ROOT/.gitignore"
fi
