// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errDaemonWriter struct{}

func (errDaemonWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("synthetic daemon output failure")
}

func writeFakeLaunchctl(t *testing.T, exitCode int, listOutput string) {
	t.Helper()
	binDir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  printf '%%s\\n' %q\nfi\nexit %d\n", listOutput, exitCode)
	scriptPath := filepath.Join(binDir, "launchctl")
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDaemonCoverage_StatusTopAndFlagErrorBoundaries(t *testing.T) {
	projectRoot := setupTestProject(t)

	// 1. Online status returns empty daemons for a specific target -> "not found in overseer status"
	setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{Success: true, Daemons: nil}
	})
	_, err := executeDaemonCmd(t, projectRoot, "status", "ghost-worker")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `daemon "ghost-worker" not found in overseer status`)

	// 2. Strict health check reports unverifiable overseer state
	err = evaluateStrictDaemonHealthFromProbe(overseer.OverseerProbeResult{
		State:            overseer.OverseerStateUnverifiable,
		InspectionReason: "sandbox eperm",
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overseer status is unknown")

	// 3. FlagBag error paths across commands when flags are missing
	statusCmd := newStatusCmd()
	cli.SetContext(statusCmd, cli.ContextForProjectRoot(projectRoot))
	statusCmd.SetContext(context.Background())
	statusCmd.ResetFlags()
	require.Error(t, statusCmd.RunE(statusCmd, nil))

	restartCmd := newRestartCmd()
	restartCmd.ResetFlags()
	require.Error(t, restartCmd.RunE(restartCmd, nil))

	recycleCmd := newRecycleCmd()
	recycleCmd.ResetFlags()
	require.Error(t, recycleCmd.RunE(recycleCmd, nil))

	addCmd := newAddCmd()
	addCmd.ResetFlags()
	require.Error(t, addCmd.RunE(addCmd, []string{"w1", "echo"}))

	installCmd := newServiceInstallCmd()
	installCmd.ResetFlags()
	require.Error(t, installCmd.RunE(installCmd, nil))

	// 4. FormatOutput writer failure in status and top
	failStatus := NewDaemonCmd()
	failStatus.SetOut(errDaemonWriter{})
	failStatus.SetErr(new(bytes.Buffer))
	cli.SetContext(failStatus, cli.ContextForProjectRoot(projectRoot))
	failStatus.SetArgs([]string{"status", "--format", "json"})
	require.Error(t, failStatus.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), errDaemonWriter{})))

	topCmd := newTopCmdWithInspector(&mockTopInspector{testProcs: 1})
	topCmd.SetOut(errDaemonWriter{})
	topCmd.SetErr(new(bytes.Buffer))
	cli.SetContext(topCmd, cli.ContextForProjectRoot(projectRoot))
	topCmd.SetArgs([]string{"--format", "json"})
	require.Error(t, topCmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), errDaemonWriter{})))
}

func TestDaemonCoverage_RunLifecycleAndProviderErrors(t *testing.T) {
	// 1. Already-running lock with failing output writer logs swallowed error and returns nil
	lockedRoot := setupTestProject(t)
	releaseLock, err := singleton.Guard(lockedRoot, "overseer")
	require.NoError(t, err)
	defer releaseLock()

	lockedCmd := NewDaemonCmd()
	lockedCmd.SetOut(errDaemonWriter{})
	lockedCmd.SetErr(new(bytes.Buffer))
	cli.SetContext(lockedCmd, cli.ContextForProjectRoot(lockedRoot))
	lockedCmd.SetArgs([]string{"run"})
	require.NoError(t, lockedCmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), errDaemonWriter{})))

	// 2. ProcessGroupManager provider error propagates cleanly
	origProvider := defaultProcessGroupManagerProvider
	t.Cleanup(func() { defaultProcessGroupManagerProvider = origProvider })

	defaultProcessGroupManagerProvider = func(bool) (*overseer.ProcessGroupManager, error) {
		return nil, errors.New("synthetic pgmgr failure")
	}
	errRoot := setupTestProject(t)
	_, err = executeDaemonCmd(t, errRoot, "run")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialize process group manager")

	// 3. Full daemon run startup -> IPC shutdown signal -> clean stop
	runRoot := setupTestProject(t)
	reg, err := loadDaemonRegistry(runRoot)
	require.NoError(t, err)
	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, overseer.DesiredStateDisabled))
	}
	defaultProcessGroupManagerProvider = func(bool) (*overseer.ProcessGroupManager, error) {
		return origProvider(false)
	}

	runErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_daemon_run_lifecycle", "running overseer command until IPC shutdown").StartSimple(func() {
		_, runErr := executeDaemonCmd(t, runRoot, "run")
		runErrCh <- runErr
	})

	client := overseer.NewIPCClient(overseer.SocketPath(runRoot))
	testkit.Eventually(t, 3*time.Second, 10*time.Millisecond, client.IsRunning)

	_, err = sendOverseerAction(context.Background(), client, "shutdown", "")
	require.NoError(t, err)

	select {
	case runErr := <-runErrCh:
		require.NoError(t, runErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for daemon run to shut down")
	}
}

func TestDaemonCoverage_AdoptRunningOverseerAndTerminatePID(t *testing.T) {
	// 1. Blank projectRoot returns (0, false)
	pid, adopted := adoptRunningOverseerForRoot(context.Background(), "   ")
	assert.Equal(t, 0, pid)
	assert.False(t, adopted)

	// 2. Idle projectRoot returns (0, false)
	idleRoot := setupTestProject(t)
	pid, adopted = adoptRunningOverseerForRoot(context.Background(), idleRoot)
	assert.Equal(t, 0, pid)
	assert.False(t, adopted)

	// 3. Active lock + mock IPC shutdown releases lock without invoking terminatePID on self
	activeRoot := setupTestProject(t)
	releaseLock, err := singleton.Guard(activeRoot, "overseer")
	require.NoError(t, err)
	defer releaseLock()

	setupMockIPCServerWithHandler(t, activeRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		if req.Action == "shutdown" {
			releaseLock()
		}
		return overseer.IPCResponse{Success: true}
	})
	pid, adopted = adoptRunningOverseerForRoot(context.Background(), activeRoot)
	assert.Equal(t, os.Getpid(), pid)
	assert.True(t, adopted)

	// 4. adoptRunningOverseer nil context, zero durations, shutdown error, probe error
	calls := 0
	pid, adopted = adoptRunningOverseer(
		nilContext,
		idleRoot,
		func(string) (bool, int, error) {
			calls++
			if calls == 1 {
				return true, 9001, nil
			}
			return false, 0, errors.New("probe error")
		},
		func(context.Context, string) error { return errors.New("ipc shutdown failed") },
		nil,
		0,
		0,
	)
	assert.Equal(t, 9001, pid)
	assert.True(t, adopted)

	// 5. Canceled context + failing sigtermFn returns (prevPID, false) immediately
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	pid, adopted = adoptRunningOverseer(
		canceledCtx,
		idleRoot,
		func(string) (bool, int, error) { return true, 9002, nil },
		nil,
		func(int) error { return errors.New("sigterm failed") },
		10*time.Millisecond,
		5*time.Millisecond,
	)
	assert.Equal(t, 9002, pid)
	assert.False(t, adopted)

	// 6. terminatePID on a managed disposable child process
	if runtime.GOOS != "windows" {
		child := testkit.ManagedCommand(t, context.Background(), "/bin/sh", "-c", "sleep 30")
		require.NoError(t, child.Start())
		require.NoError(t, terminatePID(child.Process.Pid))
		if waitErr := child.Wait(); waitErr == nil {
			t.Log("child exited cleanly after SIGTERM")
		}
	}
}

func TestDaemonCoverage_ServiceInstallAndErrorBoundaries(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("LaunchAgent service boundaries are darwin-specific")
	}

	t.Setenv("HOME", t.TempDir())
	launchDir := filepath.Join(t.TempDir(), "LaunchAgents")
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", launchDir)

	projectRoot := setupTestProject(t)
	label := overseer.ResolveOverseerLabelForRoot(projectRoot)

	// 1. Successful service install with --root "" (defaults to context root) and adopted previous PID
	releaseLock, err := singleton.Guard(projectRoot, "overseer")
	require.NoError(t, err)
	defer releaseLock()
	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		if req.Action == "shutdown" {
			releaseLock()
		}
		return overseer.IPCResponse{Success: true}
	})
	writeFakeLaunchctl(t, 0, fmt.Sprintf("4242\t0\t%s", label))

	out, err := executeDaemonCmd(t, projectRoot, "service", "install", "--binary", "/usr/bin/true", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, label)
	assert.Contains(t, out, "adopted_previous_pid")

	// 2. Failing launchctl returns errors from service install and service status
	writeFakeLaunchctl(t, 1, "")
	_, err = executeDaemonCmd(t, projectRoot, "service", "install", "--root", projectRoot, "--binary", "/usr/bin/true")
	require.Error(t, err)
	_, err = executeDaemonCmd(t, projectRoot, "service", "status")
	require.Error(t, err)

	// 3. Invalid LaunchAgents path under a regular file causes ENOTDIR in cleanup-legacy & uninstall
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644))
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", filepath.Join(blockerFile, "LaunchAgents"))

	_, err = executeDaemonCmd(t, projectRoot, "service", "cleanup-legacy")
	require.Error(t, err)

	writeFakeLaunchctl(t, 0, "")
	_, err = executeDaemonCmd(t, projectRoot, "service", "uninstall")
	require.NoError(t, err)

	// 4. Empty HOME and ZQK_LAUNCH_AGENTS_DIR causes LaunchAgentsDir error in service uninstall
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", "")
	t.Setenv("HOME", "")
	_, err = executeDaemonCmd(t, projectRoot, "service", "uninstall")
	require.Error(t, err)
}
