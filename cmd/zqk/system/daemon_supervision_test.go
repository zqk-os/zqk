package system

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func startMockOverseerSocket(t *testing.T, projectRoot string) (requests func() []overseer.IPCRequest) {
	t.Helper()
	sockPath := overseer.SocketPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(sockPath), paths.DirPerm755))
	_ = fileutil.Remove(sockPath)

	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)

	var (
		mu   sync.Mutex
		reqs []overseer.IPCRequest
		wg   sync.WaitGroup
	)

	wg.Add(1)
	goroutinelabels.NewGoroutine("test_mock_overseer_ipc", "accept mock overseer IPC connections in test").
		WithCleanup(wg.Done).
		StartSimple(func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				func(c net.Conn) {
					defer func() { _ = c.Close() }()
					scanner := bufio.NewScanner(c)
					if !scanner.Scan() {
						return
					}
					var req overseer.IPCRequest
					if unmarshalErr := json.Unmarshal(scanner.Bytes(), &req); unmarshalErr != nil {
						return
					}
					mu.Lock()
					reqs = append(reqs, req)
					mu.Unlock()
					_ = json.NewEncoder(c).Encode(overseer.IPCResponse{Success: true})
				}(conn)
			}
		})

	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
		_ = fileutil.Remove(sockPath)
	})

	return func() []overseer.IPCRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]overseer.IPCRequest, len(reqs))
		copy(out, reqs)
		return out
	}
}

func TestEnsureSupervisedDaemonRegistry_NoOverseerLeavesZeroUnsupervisedDaemons(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))

	require.NoError(t, ensureSupervisedDaemonRegistry(context.Background(), root, nil))

	regPath := overseer.DefaultRegistryPath(root)
	require.True(t, fileutil.Exists(regPath), "overseer daemon registry must be seeded")

	reg := overseer.NewRegistry(regPath)
	require.NoError(t, reg.Load())
	ambSpec, ok := reg.Get(supervisedDaemonNameAmbient)
	require.True(t, ok, "ambient must be registered in default overseer registry")
	assert.Equal(t, overseer.DesiredStateEnabled, ambSpec.DesiredState)

	running, pid, err := singleton.IsDaemonRunning(root, supervisedDaemonNameAmbient)
	require.NoError(t, err)
	assert.False(t, running, "init/agent-onboard must not spawn an unsupervised standalone ambient daemon")
	assert.Zero(t, pid)

	st := overseer.DaemonStatus{
		Name:         supervisedDaemonNameAmbient,
		DesiredState: ambSpec.DesiredState,
		ActualState:  overseer.ActualStateStopped,
	}
	overseer.EnrichDaemonStatus(root, &st, overseer.CurrentBinaryFingerprint())
	assert.Equal(t, overseer.ActualStateStopped, st.ActualState)
	assert.False(t, st.Supervised)
	assert.Zero(t, st.PID)
}

func TestEnsureSupervisedDaemonRegistry_RunningOverseerRequestsSupervisedStart(t *testing.T) {
	t.Run("enabled ambient sends start to project overseer", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
		getReqs := startMockOverseerSocket(t, root)

		require.NoError(t, ensureSupervisedDaemonRegistry(context.Background(), root, nil))

		reqs := getReqs()
		var startTargets []string
		for _, r := range reqs {
			if r.Action == overseerIPCActionStart {
				startTargets = append(startTargets, r.Target)
			}
		}
		assert.Equal(t, []string{supervisedDaemonNameAmbient}, startTargets)

		running, pid, err := singleton.IsDaemonRunning(root, supervisedDaemonNameAmbient)
		require.NoError(t, err)
		assert.False(t, running)
		assert.Zero(t, pid)
	})

	t.Run("disabled ambient respects operator desired state", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
		reg := overseer.NewRegistry(overseer.DefaultRegistryPath(root))
		require.NoError(t, reg.Load())
		require.NoError(t, reg.SetDesiredState(supervisedDaemonNameAmbient, overseer.DesiredStateDisabled))

		getReqs := startMockOverseerSocket(t, root)
		require.NoError(t, ensureSupervisedDaemonRegistry(context.Background(), root, nil))

		for _, r := range getReqs() {
			assert.NotEqual(t, overseerIPCActionStart, r.Action, "disabled ambient must not be started")
		}
	})

	t.Run("empty project root is a safe no-op", func(t *testing.T) {
		assert.NoError(t, ensureSupervisedDaemonRegistry(context.Background(), "", nil))
	})
}

func TestEnsureSupervisedDaemonRegistry_ProjectScopedIsolation(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(rootA, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(rootB, paths.ProjectDataDir), paths.DirPerm755))

	getReqsA := startMockOverseerSocket(t, rootA)

	require.NoError(t, ensureSupervisedDaemonRegistry(context.Background(), rootB, nil))

	assert.Empty(t, getReqsA(), "project B must never contact project A's overseer socket")
}
