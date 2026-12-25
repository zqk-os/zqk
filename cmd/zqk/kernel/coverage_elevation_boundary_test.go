package kernel

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/kernel/steward"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func prepareUnrootedCommand(t *testing.T, cmd *cobra.Command) context.CancelFunc {
	t.Helper()
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	mockSp := &mockPlanStorage{res: &storage.QueryResult{}}
	cmd.SetContext(cli.WithStorageProvider(ctx, mockSp))
	cli.SetContext(cmd, cli.ContextForProjectRoot(""))
	return cancel
}

func TestResolveStewardDaemon_EmptyProjectRootError(t *testing.T) {
	cmd := &cobra.Command{}
	cancel := prepareUnrootedCommand(t, cmd)
	defer cancel()

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)

	daemon, root, err := resolveStewardDaemon(proc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
	assert.Nil(t, daemon)
	assert.Empty(t, root)
}

func TestStewardDaemonAndSweepCmd_UnrootedProjectRootErrors(t *testing.T) {
	daemonCmd := newStewardDaemonCmd()
	cancelDaemon := prepareUnrootedCommand(t, daemonCmd)
	defer cancelDaemon()
	err := daemonCmd.ExecuteContext(daemonCmd.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	sweepCmd := newStewardSweepCmd()
	cancelSweep := prepareUnrootedCommand(t, sweepCmd)
	defer cancelSweep()
	err = sweepCmd.ExecuteContext(sweepCmd.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestStewardDaemonCmd_SingletonLockNonContentionError(t *testing.T) {
	tmpRoot := t.TempDir()
	// Place a regular file where the singleton lock parent directory must exist so
	// singleton.Guard fails deterministically across macOS and Linux (even as root).
	lockParent := filepath.Dir(singleton.LockFilePath(tmpRoot, "steward"))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(lockParent), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(lockParent, []byte("not-a-directory"), paths.FilePerm644))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := newStewardDaemonCmd()
	mockSp := &mockPlanStorage{res: &storage.QueryResult{}}
	cmd.SetContext(cli.WithStorageProvider(ctx, mockSp))
	cli.SetContext(cmd, cli.ContextForProjectRoot(tmpRoot))

	err := cmd.ExecuteContext(cmd.Context())
	require.Error(t, err)
	var alreadyRunning *singleton.ErrDaemonAlreadyRunning
	assert.NotErrorAs(t, err, &alreadyRunning)
}

func TestStewardSweepErrorPaths_NilDaemonBoundaries(t *testing.T) {
	t.Parallel()

	logger := logging.GetLoggerFromProfile("")
	assert.NotPanics(t, func() {
		runDaemonSweepOnce(context.Background(), logger, nil, "Initial kernel steward sweep error")
	})

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetContext(context.Background())

	err := executeSweepAndFormat(cmd, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, steward.ErrInvalidConfiguration)
	assert.Contains(t, err.Error(), "execute kernel steward sweep")
}
