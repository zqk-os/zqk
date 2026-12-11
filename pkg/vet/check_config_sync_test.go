package vet

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunner_ConfigSyncSuiteReportsOrphanWithFileAndLine(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	timeoutsPath := filepath.Join(tmp, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(timeoutsPath)))
	require.NoError(t, fileutil.WriteStandardFile(timeoutsPath, []byte(`default_max: 4h
rules:
  - pattern: "system ghost-cmd"
    timeout: 5m
`)))

	root := &cobra.Command{Use: "zqk"}
	sys := &cobra.Command{Use: "system", Short: "System"}
	sys.AddCommand(&cobra.Command{Use: "check", Short: "Check"})
	root.AddCommand(sys)

	cfg := DefaultConfig()
	runner := NewRunner(tmp, cfg)
	runner.RootCommand = root

	report, err := runner.Run(RunOptions{Suites: []string{"config_sync"}})
	require.NoError(t, err)
	assert.False(t, report.Passed)

	res, ok := report.SuiteResults["config_sync"]
	require.True(t, ok)
	assert.False(t, res.Passed)

	foundOrphan := false
	for _, f := range res.Findings {
		if f.CheckID == "config_sync/command_timeouts/orphan" && f.File == "config/command_timeouts.yaml" && f.Line == 3 {
			foundOrphan = true
		}
	}
	assert.True(t, foundOrphan, "expected orphan finding at config/command_timeouts.yaml:3, got: %+v", res.Findings)
}
