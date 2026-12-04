package overseer_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOverseerIPC_LongProjectRootBindsAndDials(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	deepRoot := filepath.Join(
		t.TempDir(),
		"very-long-workspace-segment-overseer-0123456789",
		"nested-project-root-overseer-0123456789",
	)
	require.NoError(t, fileutil.MkdirAll(deepRoot, 0o755))
	require.Greater(t, len(deepRoot), 90)

	sockPath := overseer.SocketPath(deepRoot)
	require.LessOrEqual(t, len(sockPath), paths.MaxUnixSocketPathBytes)
	t.Cleanup(func() {
		_ = fileutil.Remove(sockPath)
		if paths.IsShortRuntimeSocketPath(sockPath) {
			_ = fileutil.Remove(filepath.Dir(sockPath))
		}
	})

	reg := overseer.NewRegistry(filepath.Join(deepRoot, "registry.json"))
	require.NoError(t, reg.Load())

	pgMgr, err := overseer.NewProcessGroupManager(false)
	require.NoError(t, err)

	sup := overseer.NewSupervisor(deepRoot, reg, pgMgr)
	server := overseer.NewIPCServer(sockPath, sup)
	require.NoError(t, server.Start())
	defer func() { _ = server.Stop() }()

	client := overseer.NewIPCClient(sockPath)
	require.True(t, client.IsRunning(), "IPC client must reach overseer over resolved short socket path")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := client.Send(ctx, overseer.IPCRequest{Action: "status"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.NotEmpty(t, resp.Daemons)
}

func TestSupervisor_SurfacesStderrInLastErrorOnStartupFailure(t *testing.T) {
	tempDir := t.TempDir()
	reg := overseer.NewRegistry(filepath.Join(tempDir, "registry.json"))
	require.NoError(t, reg.Load())

	// Disable default daemons so only our synthetic failing daemon runs
	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
	}

	require.NoError(t, reg.Set(&overseer.DaemonSpec{
		Name:         "failing-daemon",
		Command:      []string{"failing-daemon"},
		DesiredState: overseer.DesiredStateEnabled,
		BackoffMin:   5 * time.Second,
		BackoffMax:   10 * time.Second,
	}))

	pgMgr, err := overseer.NewProcessGroupManager(false)
	require.NoError(t, err)

	sup := overseer.NewSupervisor(tempDir, reg, pgMgr)
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "echo 'Error: bind unix socket /long/path.sock: invalid argument' >&2; exit 1")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, sup.Reconcile(ctx))

	require.Eventually(t, func() bool {
		st, stErr := sup.GetStatus("failing-daemon")
		if stErr != nil || st == nil {
			return false
		}
		return st.ActualState == overseer.ActualStateBackoff && st.LastError != ""
	}, 3*time.Second, 25*time.Millisecond, "expected failing daemon to transition to backoff with LastError populated")

	st, err := sup.GetStatus("failing-daemon")
	require.NoError(t, err)
	assert.Contains(t, st.LastError, "exit status 1")
	assert.Contains(t, st.LastError, "bind unix socket /long/path.sock: invalid argument")
}
