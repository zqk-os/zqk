package overseer_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func startStandaloneHelper(t *testing.T, projectRoot, daemonName string) (*exec.Cmd, int) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(),
		"TEST_OVERSEER_HELPER=1",
		"TEST_OVERSEER_HELPER_MODE=standalone_daemon",
		"ZQK_PROJECT_ROOT="+projectRoot,
		"TEST_OVERSEER_DAEMON_NAME="+daemonName,
	)
	require.NoError(t, cmd.Start())

	waitDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_standalone_helper_wait", "reap standalone helper process in adoption test").
		StartSimple(func() {
			waitDone <- cmd.Wait()
		})
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
	})

	pid := cmd.Process.Pid
	require.Eventually(t, func() bool {
		running, lockPID, err := singleton.IsDaemonRunning(projectRoot, daemonName)
		return err == nil && running && lockPID == pid
	}, 3*time.Second, 25*time.Millisecond, "standalone %s helper did not acquire singleton lock", daemonName)

	return cmd, pid
}

func disableAllDefaults(t *testing.T, reg *overseer.Registry) {
	t.Helper()
	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
	}
}

func TestSupervisor_AdoptsStandaloneDaemonAndStopsCleanly(t *testing.T) {
	projectRoot, err := fileutil.MkdirTemp("/tmp", "zqk-adopt-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = fileutil.RemoveAll(projectRoot) })

	// Pre-start standalone ambient and scheduler daemons before the overseer exists.
	_, standaloneAmbPID := startStandaloneHelper(t, projectRoot, "ambient")
	_, standaloneSchedPID := startStandaloneHelper(t, projectRoot, "scheduler")

	reg := overseer.NewRegistry(overseer.DefaultRegistryPath(projectRoot))
	require.NoError(t, reg.Load())
	disableAllDefaults(t, reg)

	for _, name := range []string{"ambient", "scheduler"} {
		require.NoError(t, reg.Set(&overseer.DaemonSpec{
			Name:          name,
			Command:       []string{os.Args[0]},
			DesiredState:  overseer.DesiredStateEnabled,
			RestartPolicy: overseer.RestartPolicyAlways,
			BackoffMin:    100 * time.Millisecond,
			BackoffMax:    1 * time.Second,
			WorkingDir:    os.TempDir(),
			Env: map[string]string{
				"TEST_OVERSEER_HELPER":      "1",
				"TEST_OVERSEER_HELPER_MODE": "standalone_daemon",
				"TEST_OVERSEER_DAEMON_NAME": name,
			},
		}))
	}

	pgMgr, err := overseer.NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := overseer.NewSupervisor(projectRoot, reg, pgMgr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, sup.Start(ctx, 50*time.Millisecond))
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		_ = sup.Stop(stopCtx)
	})

	// Both daemons must transition to supervised=true with new PIDs holding the singleton locks.
	if !assert.Eventually(t, func() bool {
		ambSt, errA := sup.GetStatus("ambient")
		schedSt, errS := sup.GetStatus("scheduler")
		if errA != nil || errS != nil {
			return false
		}
		if ambSt.ActualState != overseer.ActualStateRunning || !ambSt.Supervised || ambSt.PID == 0 || ambSt.PID == standaloneAmbPID {
			return false
		}
		if schedSt.ActualState != overseer.ActualStateRunning || !schedSt.Supervised || schedSt.PID == 0 || schedSt.PID == standaloneSchedPID {
			return false
		}
		ambRunning, ambLockPID, _ := singleton.IsDaemonRunning(projectRoot, "ambient")
		schedRunning, schedLockPID, _ := singleton.IsDaemonRunning(projectRoot, "scheduler")
		return ambRunning && ambLockPID == ambSt.PID && schedRunning && schedLockPID == schedSt.PID
	}, 5*time.Second, 50*time.Millisecond) {
		ambSt, _ := sup.GetStatus("ambient")
		schedSt, _ := sup.GetStatus("scheduler")
		ambRunning, ambLockPID, _ := singleton.IsDaemonRunning(projectRoot, "ambient")
		schedRunning, schedLockPID, _ := singleton.IsDaemonRunning(projectRoot, "scheduler")
		t.Fatalf("overseer did not adopt standalone daemons:\nambient=%+v (lock=%v pid=%d orig=%d)\nscheduler=%+v (lock=%v pid=%d orig=%d)",
			ambSt, ambRunning, ambLockPID, standaloneAmbPID, schedSt, schedRunning, schedLockPID, standaloneSchedPID)
	}

	// Stopping the overseer must cleanly terminate both adopted daemons (none survive).
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	require.NoError(t, sup.Stop(stopCtx))

	require.Eventually(t, func() bool {
		ambRunning, _, _ := singleton.IsDaemonRunning(projectRoot, "ambient")
		schedRunning, _, _ := singleton.IsDaemonRunning(projectRoot, "scheduler")
		return !ambRunning && !schedRunning
	}, 3*time.Second, 50*time.Millisecond, "adopted daemons survived overseer shutdown")
}

func TestEnrichDaemonStatus_EmitsAdoptionHintWhenRunningUnsupervised(t *testing.T) {
	projectRoot := t.TempDir()
	currentBin := overseer.BinaryFingerprint{
		Path:    "/bin/zqk",
		Version: "v0.11.4",
		Mtime:   time.Now().Unix(),
		SHA256:  "curr-sha",
	}
	expectedRecycleCmd := paths.CLIUsage("daemon", "recycle")

	t.Run("enabled running without supervision emits recycle hint", func(t *testing.T) {
		st := overseer.DaemonStatus{
			Name:         "ambient",
			DesiredState: overseer.DesiredStateEnabled,
			ActualState:  overseer.ActualStateRunning,
			PID:          43210,
			Supervised:   false,
		}
		overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
		assert.False(t, st.Supervised)
		assert.Contains(t, st.Hint, "running unsupervised")
		assert.Contains(t, st.Hint, expectedRecycleCmd)
	})

	t.Run("enabled running (unsupervised) without lock emits recycle hint", func(t *testing.T) {
		st := overseer.DaemonStatus{
			Name:         "scheduler",
			DesiredState: overseer.DesiredStateEnabled,
			ActualState:  overseer.ActualStateRunningUnsupervised,
			PID:          43211,
			Supervised:   false,
		}
		overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
		assert.False(t, st.Supervised)
		assert.Contains(t, st.Hint, "running unsupervised")
		assert.Contains(t, st.Hint, expectedRecycleCmd)
	})

	t.Run("disabled running unsupervised does not emit adoption hint", func(t *testing.T) {
		st := overseer.DaemonStatus{
			Name:         "fswatcher",
			DesiredState: overseer.DesiredStateDisabled,
			ActualState:  overseer.ActualStateRunning,
			PID:          43212,
			Supervised:   false,
		}
		overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
		assert.False(t, st.Supervised)
		assert.Empty(t, st.Hint)
	})
}

func TestSupervisor_DoesNotAdoptDisabledForeignOrGoTestDaemon(t *testing.T) {
	t.Run("never adopts or kills disabled daemon", func(t *testing.T) {
		projectRoot, err := fileutil.MkdirTemp("/tmp", "zqk-adopt-dis-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = fileutil.RemoveAll(projectRoot) })

		_, standalonePID := startStandaloneHelper(t, projectRoot, "ambient")

		reg := overseer.NewRegistry(overseer.DefaultRegistryPath(projectRoot))
		require.NoError(t, reg.Load())
		disableAllDefaults(t, reg)

		pgMgr, err := overseer.NewProcessGroupManager(false)
		require.NoError(t, err)
		sup := overseer.NewSupervisor(projectRoot, reg, pgMgr)
		sup.SetStandaloneStopper(func(_ context.Context, pid int, _ time.Duration) error {
			t.Fatalf("unexpected standalone termination for disabled daemon pid %d", pid)
			return nil
		})

		require.NoError(t, sup.Reconcile(context.Background()))

		running, lockPID, err := singleton.IsDaemonRunning(projectRoot, "ambient")
		require.NoError(t, err)
		assert.True(t, running)
		assert.Equal(t, standalonePID, lockPID)
	})

	t.Run("never adopts or kills foreign-root daemon", func(t *testing.T) {
		localRoot, err := fileutil.MkdirTemp("/tmp", "zqk-adopt-loc-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = fileutil.RemoveAll(localRoot) })

		foreignRoot, err := fileutil.MkdirTemp("/tmp", "zqk-adopt-for-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = fileutil.RemoveAll(foreignRoot) })

		_, foreignPID := startStandaloneHelper(t, foreignRoot, "ambient")

		// Hardlink foreign lock into localRoot to simulate a shared/copied lock inode.
		foreignLock := singleton.LockFilePath(foreignRoot, "ambient")
		localLock := singleton.LockFilePath(localRoot, "ambient")
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(localLock), paths.DirPerm755))
		require.NoError(t, os.Link(foreignLock, localLock))

		reg := overseer.NewRegistry(overseer.DefaultRegistryPath(localRoot))
		require.NoError(t, reg.Load())
		disableAllDefaults(t, reg)
		require.NoError(t, reg.Set(&overseer.DaemonSpec{
			Name:         "ambient",
			Command:      []string{os.Args[0]},
			DesiredState: overseer.DesiredStateEnabled,
			BackoffMin:   100 * time.Millisecond,
			BackoffMax:   1 * time.Second,
			Env: map[string]string{
				"TEST_OVERSEER_HELPER":      "1",
				"TEST_OVERSEER_HELPER_MODE": "worker",
			},
		}))

		pgMgr, err := overseer.NewProcessGroupManager(false)
		require.NoError(t, err)
		sup := overseer.NewSupervisor(localRoot, reg, pgMgr)
		sup.SetStandaloneStopper(func(_ context.Context, pid int, _ time.Duration) error {
			t.Fatalf("unexpected termination of foreign-root pid %d", pid)
			return nil
		})
		t.Cleanup(func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = sup.Stop(stopCtx)
		})

		require.NoError(t, sup.Reconcile(context.Background()))

		// Foreign daemon must still be alive and holding its own lock.
		running, lockPID, err := singleton.IsDaemonRunning(foreignRoot, "ambient")
		require.NoError(t, err)
		assert.True(t, running)
		assert.Equal(t, foreignPID, lockPID)
	})

	t.Run("never kills Go test binary without explicit helper opt-in", func(t *testing.T) {
		projectRoot, err := fileutil.MkdirTemp("/tmp", "zqk-adopt-gotest-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = fileutil.RemoveAll(projectRoot) })

		_, standalonePID := startStandaloneHelper(t, projectRoot, "ambient")

		reg := overseer.NewRegistry(overseer.DefaultRegistryPath(projectRoot))
		require.NoError(t, reg.Load())
		disableAllDefaults(t, reg)
		// Note: no TEST_OVERSEER_HELPER env and no custom stopper -> must refuse to kill *.test PID.
		require.NoError(t, reg.Set(&overseer.DaemonSpec{
			Name:         "ambient",
			Command:      []string{"ambient", "daemon"},
			DesiredState: overseer.DesiredStateEnabled,
			BackoffMin:   100 * time.Millisecond,
			BackoffMax:   1 * time.Second,
		}))

		pgMgr, err := overseer.NewProcessGroupManager(false)
		require.NoError(t, err)
		sup := overseer.NewSupervisor(projectRoot, reg, pgMgr)

		require.NoError(t, sup.Reconcile(context.Background()))

		st, err := sup.GetStatus("ambient")
		require.NoError(t, err)
		assert.Contains(t, st.LastError, "Go test binary")
		assert.False(t, st.Supervised)

		running, lockPID, err := singleton.IsDaemonRunning(projectRoot, "ambient")
		require.NoError(t, err)
		assert.True(t, running)
		assert.Equal(t, standalonePID, lockPID)
	})
}
