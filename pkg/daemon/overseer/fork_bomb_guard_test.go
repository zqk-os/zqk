package overseer_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
)

func TestSupervisor_RefusesToSpawnGoTestBinaryWithoutHelperEnv(t *testing.T) {
	tempDir := t.TempDir()
	reg := overseer.NewRegistry(filepath.Join(tempDir, "registry.json"))
	require.NoError(t, reg.Load())

	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
	}

	// Subcommand falls back to fileutil.Executable() (which is *.test under `go test`).
	require.NoError(t, reg.Set(&overseer.DaemonSpec{
		Name:         "recursive-test-guard",
		Command:      []string{"scheduler", "start", "--foreground"},
		DesiredState: overseer.DesiredStateEnabled,
		BackoffMin:   5 * time.Second,
		BackoffMax:   10 * time.Second,
	}))

	pgMgr, err := overseer.NewProcessGroupManager(false)
	require.NoError(t, err)

	sup := overseer.NewSupervisor(tempDir, reg, pgMgr)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, sup.Reconcile(ctx))

	st, err := sup.GetStatus("recursive-test-guard")
	require.NoError(t, err)
	assert.NotEqual(t, overseer.ActualStateRunning, st.ActualState)
	assert.Contains(t, st.LastError, "fork-bomb guard")
}
