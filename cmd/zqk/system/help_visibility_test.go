package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

func TestSystemHelpDeclutter_VisibilityAndBackwardsCompatibility(t *testing.T) {
	sysCmd := NewSystemCmd()

	visible := make(map[string]bool)
	for _, sub := range sysCmd.Commands() {
		if !sub.Hidden {
			visible[sub.Name()] = true
		}
	}

	assert.LessOrEqual(t, len(visible), 25,
		"visible `zqk system` subcommands must stay concise (<= 25), got %d: %v", len(visible), visible)
	assert.GreaterOrEqual(t, len(visible), 10,
		"visible `zqk system` subcommands should still include everyday ops, got %d", len(visible))

	coreVisible := []string{
		"check",
		"align",
		"status",
		"sync-specs",
		"sync-git-hooks",
		"dashboard",
		"metrics",
		"truth-sentinel",
		"validate",
		"check-policy",
		"improvement-report",
		"git",
	}
	for _, name := range coreVisible {
		found, _, err := sysCmd.Find([]string{name})
		require.NoError(t, err, "everyday subcommand %q must resolve via Find()", name)
		require.NotNil(t, found, "everyday subcommand %q must be registered", name)
		assert.Equal(t, name, found.Name())
		assert.False(t, found.Hidden, "everyday subcommand %q must remain visible in --help", name)
	}

	hiddenAliases := map[string]string{
		"init":          "init",
		"agent-onboard": "onboard",
	}
	for name, canonical := range hiddenAliases {
		found, _, err := sysCmd.Find([]string{name})
		require.NoError(t, err, "hidden alias subcommand %q must remain callable via Find()", name)
		require.NotNil(t, found, "hidden alias subcommand %q must remain registered", name)
		assert.Equal(t, name, found.Name())
		assert.True(t, found.Hidden, "declared alias subcommand %q must be hidden from default --help", name)
		assert.Equal(t, canonical, clipkg.DeclaredAliasTarget(found), "declared alias %q must point to %q", name, canonical)
	}

	hiddenInternal := []string{
		"compact-wal",
		"compact-journal",
		"migrate-cas",
		"materialize-agent-chat-channel",
		"ambient-daemon",
		"fswatcher-daemon",
		"data-cells",
		"cleanup-duplicates",
		"cleanup-quarantine",
		"emergency-manager",
		"audit-milestones",
		"audit-report",
		"audit-stream",
		"ensure-retention-jobs",
		"export-gate",
		"federate",
		"evolve",
		"holon",
		"holon-status",
		"health-data",
		"kernel-integrity",
		"object-count-report",
		"object-hygiene-scan",
		"orchestrate-batch",
		"cli-hooks",
		"generate-agent-configs",
		"clean-branches",
		"disk-usage",
		"vendor-purge",
	}
	for _, name := range hiddenInternal {
		found, _, err := sysCmd.Find([]string{name})
		require.NoError(t, err, "hidden internal subcommand %q must remain callable via Find()", name)
		require.NotNil(t, found, "hidden internal subcommand %q must remain registered", name)
		assert.Equal(t, name, found.Name())
		assert.True(t, found.Hidden, "internal subcommand %q must be hidden from default --help", name)
	}
}
