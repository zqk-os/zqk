package resourcehygiene

import (
	"errors"
	"net"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReapOrphanedProcesses_ExemptsActiveFeedServe(t *testing.T) {
	projectRoot := filepath.Clean(t.TempDir())

	origList := listProcessesHook
	origCmd := getCommandLineHook
	origActive := activeDaemonPIDsHook
	origKill := killProcessHook
	origAlive := isProcessAliveHook
	origListening := isFeedServeListeningHook
	defer func() {
		listProcessesHook = origList
		getCommandLineHook = origCmd
		activeDaemonPIDsHook = origActive
		killProcessHook = origKill
		isProcessAliveHook = origAlive
		isFeedServeListeningHook = origListening
	}()

	activeDaemonPIDsHook = func(string) (map[string]int, error) {
		return map[string]int{}, nil
	}
	isProcessAliveHook = func(int) bool { return false }

	var killedPIDs []int
	killProcessHook = func(pid int, _ syscall.Signal) error {
		killedPIDs = append(killedPIDs, pid)
		return nil
	}

	listProcessesHook = func() ([]procEntry, error) {
		return []procEntry{
			{pid: 1001, ppid: 1, exe: "zqk"},
			{pid: 1002, ppid: 1, exe: "zqk"},
			{pid: 1003, ppid: 1, exe: "zqk"},
			{pid: 1004, ppid: 1, exe: "zqk"},
		}, nil
	}
	getCommandLineHook = func(pid int) (string, error) {
		switch pid {
		case 1001:
			return filepath.Join(projectRoot, "bin", "zqk") + " feed serve --listen 127.0.0.1:8787", nil
		case 1002:
			return filepath.Join(projectRoot, "bin", "zqk") + " agent feed serve --timeout 24h", nil
		case 1003:
			return filepath.Join(projectRoot, "bin", "zqk") + " feed serve --listen 127.0.0.1:9999", nil
		case 1004:
			return filepath.Join(projectRoot, "bin", "zqk") + " status", nil
		default:
			return "", nil
		}
	}
	isFeedServeListeningHook = func(pid int, _ string) bool {
		return pid == 1001
	}

	cnt, reaped, err := ReapOrphanedProcesses(projectRoot, false)
	require.NoError(t, err)
	assert.Equal(t, 2, cnt, "expected only non-listening feed serve (1003) and orphan status (1004) to be reaped; got %v", reaped)
	assert.NotContains(t, killedPIDs, 1001, "active listening feed serve must be protected")
	assert.NotContains(t, killedPIDs, 1002, "feed serve with explicit --timeout must be protected")
	assert.Contains(t, killedPIDs, 1003, "non-listening feed serve without --timeout should be reaped")
	assert.Contains(t, killedPIDs, 1004, "ordinary orphaned command should be reaped")
}

func TestDefaultIsFeedServeListening_TCPProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	defer func() {
		if closeErr := ln.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Errorf("close listener: %v", closeErr)
		}
	}()

	assert.True(t, defaultIsFeedServeListening(0, "zqk feed serve --listen "+addr))
	assert.NoError(t, ln.Close())
	assert.False(t, defaultIsFeedServeListening(0, "zqk feed serve --listen "+addr))
}
