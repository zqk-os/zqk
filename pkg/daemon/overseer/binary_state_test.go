package overseer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsBinaryStale_VersionMtimeSHAAndStartedAt(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	base := overseer.BinaryFingerprint{
		Path:    "/usr/local/bin/zqk",
		Version: "v0.11.0",
		Mtime:   now.Unix(),
		SHA256:  "aaaa1111",
	}

	// Identical fingerprint is not stale
	assert.False(t, overseer.IsBinaryStale(base, now, base))

	// Version mismatch -> stale
	diffVersion := base
	diffVersion.Version = "v0.10.1"
	assert.True(t, overseer.IsBinaryStale(diffVersion, now, base))

	// SHA256 mismatch -> stale
	diffSHA := base
	diffSHA.SHA256 = "bbbb2222"
	assert.True(t, overseer.IsBinaryStale(diffSHA, now, base))

	// Mtime mismatch -> stale
	diffMtime := base
	diffMtime.Mtime = now.Add(-1 * time.Hour).Unix()
	assert.True(t, overseer.IsBinaryStale(diffMtime, now, base))

	// Unsupervised fallback: no recorded fingerprint, but started_at predates current binary mtime -> stale
	emptyRecorded := overseer.BinaryFingerprint{}
	assert.True(t, overseer.IsBinaryStale(emptyRecorded, now.Add(-10*time.Minute), base))

	// Unsupervised fallback: started_at is newer than current binary mtime -> not stale
	assert.False(t, overseer.IsBinaryStale(emptyRecorded, now.Add(10*time.Minute), base))
}

func TestFingerprintExecutable_Deterministic(t *testing.T) {
	dir := t.TempDir()
	binA := filepath.Join(dir, "zqk-a")
	binB := filepath.Join(dir, "zqk-b")
	require.NoError(t, fileutil.WriteFile(binA, []byte("binary-content-v1"), paths.FilePerm755))
	require.NoError(t, fileutil.WriteFile(binB, []byte("binary-content-v2"), paths.FilePerm755))

	fpA := overseer.FingerprintExecutable(binA, "v0.10.1")
	fpB := overseer.FingerprintExecutable(binB, "v0.11.0")

	assert.NotEmpty(t, fpA.Path)
	assert.NotEmpty(t, fpA.SHA256)
	assert.Greater(t, fpA.Mtime, int64(0))
	assert.Equal(t, "v0.10.1", fpA.Version)

	assert.NotEqual(t, fpA.SHA256, fpB.SHA256)
	assert.True(t, overseer.IsBinaryStale(fpA, time.Time{}, fpB))
	assert.False(t, overseer.IsBinaryStale(fpA, time.Time{}, fpA))
}

func TestEnrichDaemonStatus_UnsupervisedAndStaleDetection(t *testing.T) {
	projectRoot := t.TempDir()

	// Acquire a real project-local singleton lock for "ambient" to simulate a standalone daemon
	releaseLock, err := singleton.Guard(projectRoot, "ambient")
	require.NoError(t, err)
	defer releaseLock()

	// 1. Fresh binary (mtime older than lock started_at): running unsupervised, not stale
	freshBin := overseer.BinaryFingerprint{
		Path:    "/bin/zqk",
		Version: "v0.11.0",
		Mtime:   time.Now().Add(-5 * time.Minute).Unix(),
		SHA256:  "fresh-sha",
	}
	st := overseer.DaemonStatus{
		Name:         "ambient",
		DesiredState: overseer.DesiredStateEnabled,
		ActualState:  overseer.ActualStateStopped,
	}
	overseer.EnrichDaemonStatus(projectRoot, &st, freshBin)

	assert.Equal(t, overseer.FormatUnsupervisedState(os.Getpid()), st.ActualState)
	assert.Equal(t, os.Getpid(), st.PID)
	assert.False(t, st.Supervised)
	assert.False(t, st.StaleBinary)
	assert.Contains(t, st.Hint, "Running outside overseer")

	// 2. Upgraded binary (mtime newer than lock started_at): running unsupervised AND stale_binary=true
	upgradedBin := overseer.BinaryFingerprint{
		Path:    "/bin/zqk",
		Version: "v0.11.0",
		Mtime:   time.Now().Add(5 * time.Minute).Unix(),
		SHA256:  "new-sha",
	}
	stStale := overseer.DaemonStatus{
		Name:         "ambient",
		DesiredState: overseer.DesiredStateEnabled,
		ActualState:  overseer.ActualStateStopped,
	}
	overseer.EnrichDaemonStatus(projectRoot, &stStale, upgradedBin)

	assert.Equal(t, overseer.FormatUnsupervisedState(os.Getpid()), stStale.ActualState)
	assert.False(t, stStale.Supervised)
	assert.True(t, stStale.StaleBinary)
	assert.Contains(t, stStale.Hint, "stale binary")

	// 3. Supervised daemon running on older binary mtime/version -> stale_binary=true
	supStatus := overseer.DaemonStatus{
		Name:          "scheduler",
		DesiredState:  overseer.DesiredStateEnabled,
		ActualState:   overseer.ActualStateRunning,
		PID:           4242,
		BinaryPath:    "/bin/zqk",
		BinaryVersion: "v0.10.1",
		BinaryMtime:   time.Now().Add(-1 * time.Hour).Unix(),
		BinarySHA256:  "old-sha",
	}
	overseer.EnrichDaemonStatus(projectRoot, &supStatus, upgradedBin)
	assert.True(t, supStatus.Supervised)
	assert.True(t, supStatus.StaleBinary)
	assert.Contains(t, supStatus.Hint, "zqk daemon recycle")
}

func TestRecycleProjectDaemons_StopsOverseerAndStartsCurrentBinary(t *testing.T) {
	projectRoot, err := fileutil.MkdirTemp("/tmp", "zr-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = fileutil.RemoveAll(projectRoot) })

	binFile := filepath.Join(projectRoot, "zqk-fake")
	require.NoError(t, fileutil.WriteFile(binFile, []byte("fake-bin"), paths.FilePerm755))

	// Start a mock IPC overseer with a shutdown handler so recycle exercises graceful IPC shutdown
	reg := overseer.NewRegistry(overseer.DefaultRegistryPath(projectRoot))
	require.NoError(t, reg.Load())
	pgMgr, err := overseer.NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := overseer.NewSupervisor(projectRoot, reg, pgMgr)

	sockPath := overseer.SocketPath(projectRoot)
	server := overseer.NewIPCServer(sockPath, sup)
	shutdownCalled := make(chan struct{}, 1)
	server.SetShutdownHandler(func() {
		select {
		case shutdownCalled <- struct{}{}:
		default:
		}
		_ = server.Stop()
	})
	require.NoError(t, server.Start())
	t.Cleanup(func() { _ = server.Stop() })

	var startedRoot, startedBin string
	res, err := overseer.RecycleProjectDaemons(context.Background(), overseer.RecycleOptions{
		ProjectRoot: projectRoot,
		BinaryPath:  binFile,
		GracePeriod: 200 * time.Millisecond,
		StartOverseer: func(_ context.Context, root, bin string) (int, error) {
			startedRoot = root
			startedBin = bin
			return 98765, nil
		},
	})
	require.NoError(t, err)
	require.NotNil(t, res)

	select {
	case <-shutdownCalled:
	case <-time.After(1 * time.Second):
		t.Fatal("expected IPC shutdown handler to be invoked during recycle")
	}

	assert.Contains(t, res.StoppedDaemons, "overseer")
	assert.True(t, res.OverseerStarted)
	assert.Equal(t, 98765, res.OverseerPID)
	assert.Equal(t, filepath.Clean(projectRoot), startedRoot)
	assert.NotEmpty(t, startedBin)
	assert.Equal(t, overseer.MCPReconnectGuidance, res.MCPReconnectNote)
}
