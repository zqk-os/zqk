package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		"init",
		"agent-onboard",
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
