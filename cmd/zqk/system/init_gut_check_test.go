package system

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/configsync"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildScratchInitRootCommand() *cobra.Command {
	root := &cobra.Command{Use: "zqk"}

	for _, spec := range []struct {
		group string
		subs  []string
	}{
		{"agent", []string{"execute", "cap", "orchestrate", "sync-loop", "seat-worker", "validate", "next", "boot", "prepare-context", "launch", "feed"}},
		{"ops", []string{"level-up"}},
		{"observer", []string{"populate"}},
		{"eval", []string{"llm-scrutiny", "harness"}},
		{"system", []string{"check", "align", "doctor", "resource-hygiene", "disk-maintenance", "generate-agent-configs", "retention-tolerance", "compact-wal", "auto-fix-process-pending", "auto-fix-batch", "object-count-report", "state-restore", "spec-origination"}},
		{"ci", []string{"release-preflight"}},
		{"test", []string{"run", "discover", "dashboard"}},
		{"mcp", []string{"doctor"}},
		{"scheduler", []string{"stop"}},
		{"object", []string{"count", "create", "get", "show", "list", "update", "park", "delete", "bulk", "pplan", "draft", "promote", "ref", "import", "export", "daemon", "inspect"}},
		{"pre-commit", []string{"write-result", "aggregate", "attestation"}},
		{"grant", []string{"issue", "list", "revoke"}},
		{"attest", []string{"record", "verify", "disparity"}},
		{"automation", []string{"docman-sync"}},
		{"daemon", []string{"run", "top"}},
		{"workflow", []string{"whats-next", "gen-trace-pipeline"}},
		{"ambient", []string{"daemon"}},
		{"plan", []string{"prune"}},
		{"feed", []string{"serve", "watch", "steer", "wake"}},
		{"llm", []string{"list", "select", "test", "inspect", "serve", "status"}},
	} {
		grp := &cobra.Command{Use: spec.group, Short: spec.group}
		for _, sub := range spec.subs {
			subCmd := &cobra.Command{Use: sub, Short: sub}
			switch {
			case spec.group == "agent" && sub == "cap":
				subCmd.AddCommand(&cobra.Command{Use: "wait", Short: "wait"})
			case spec.group == "agent" && sub == "feed":
				for _, leaf := range []string{"watch", "steer", "wake"} {
					subCmd.AddCommand(&cobra.Command{Use: leaf, Short: leaf})
				}
			case spec.group == "object" && sub == "bulk":
				subCmd.AddCommand(&cobra.Command{Use: "delete", Short: "delete"})
			case spec.group == "object" && sub == "draft":
				subCmd.AddCommand(&cobra.Command{Use: "promote", Short: "promote"})
			}
			grp.AddCommand(subCmd)
		}
		root.AddCommand(grp)
	}

	root.AddCommand(&cobra.Command{Use: "new", Short: "new"})
	root.AddCommand(&cobra.Command{Use: "inspect", Short: "inspect"})
	root.AddCommand(&cobra.Command{Use: "grep", Aliases: []string{"zgrep"}, Short: "grep"})

	return root
}

func initFreshScratchProject(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	require.NoError(t, bootstrap.ExtractTo(projectRoot, logger, true))
	require.NoError(t, writeRootIsolationFiles(projectRoot, true, logger))
	require.NoError(t, writeMCPConfigFile(filepath.Join(projectRoot, paths.ProjectDataDir), true))

	return projectRoot
}

func TestInitGutCheck_FreshProjectPasses(t *testing.T) {
	projectRoot := initFreshScratchProject(t)

	findings, err := RunInitGutCheck(context.Background(), projectRoot, buildScratchInitRootCommand())
	require.NoError(t, err)

	var errFindings []configsync.Finding
	for _, f := range findings {
		if f.Severity == configsync.SeverityError {
			errFindings = append(errFindings, f)
		}
	}
	assert.Empty(t, errFindings, "freshly initialized project must pass init gut check with 0 error findings")
}

func TestInitGutCheck_FailsWhenShippedConfigOmitted(t *testing.T) {
	t.Run("missing command_timeouts.yaml", func(t *testing.T) {
		projectRoot := initFreshScratchProject(t)
		timeoutsPath := filepath.Join(projectRoot, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
		require.NoError(t, fileutil.Remove(timeoutsPath))

		findings, err := RunInitGutCheck(context.Background(), projectRoot, buildScratchInitRootCommand())
		require.NoError(t, err)
		assert.True(t, configsync.HasErrors(findings), "omitting command_timeouts.yaml must fail init gut check")

		foundMissing := false
		for _, f := range findings {
			if f.Validator == "command_timeouts" && f.Kind == configsync.FindingMissing && f.Severity == configsync.SeverityError {
				foundMissing = true
			}
		}
		assert.True(t, foundMissing, "expected Missing error from command_timeouts validator")
	})

	t.Run("missing mcp config.yaml", func(t *testing.T) {
		projectRoot := initFreshScratchProject(t)
		mcpPath := paths.MCPConfigPath(projectRoot)
		require.NoError(t, fileutil.Remove(mcpPath))

		findings, err := RunInitGutCheck(context.Background(), projectRoot, buildScratchInitRootCommand())
		require.NoError(t, err)
		assert.True(t, configsync.HasErrors(findings), "omitting .zqk/mcp/config.yaml must fail init gut check")

		foundMissing := false
		for _, f := range findings {
			if f.Validator == "mcp_exposure" && f.Kind == configsync.FindingMissing && f.Severity == configsync.SeverityError {
				foundMissing = true
			}
		}
		assert.True(t, foundMissing, "expected Missing error from mcp_exposure validator")
	})
}
