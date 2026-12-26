package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLaunchdBoundary_EmptyHomeAndFilesystemErrors(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HOME", "")

	la := &LaunchdAdapter{AvailableFunc: func() bool { return true }}
	_, err := la.getDir()
	assert.Error(t, err)
	assert.Error(t, la.Install(ctx, ServiceSpec{ID: "com.test.nohome", Executable: "/bin/true"}))
	assert.Error(t, la.Uninstall(ctx, "com.test.nohome"))
	assert.Error(t, la.Start(ctx, "com.test.nohome"))
	_, err = la.Status(ctx, "com.test.nohome")
	assert.Error(t, err)
	_, err = la.CleanupLegacy(ctx, []string{"com.test.nohome"})
	assert.Error(t, err)
}

func TestLaunchdBoundary_InstallUninstallRestartCleanupErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	blockerFile := filepath.Join(root, "blocker")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644))

	// Invalid ID reaches resolveExistingServiceFile validation error.
	la := &LaunchdAdapter{BaseDir: root, AvailableFunc: func() bool { return false }}
	assert.ErrorIs(t, la.Start(ctx, "../bad"), ErrInvalidSpec)

	// MkdirAll error when BaseDir is nested under a regular file.
	laBadDir := &LaunchdAdapter{BaseDir: filepath.Join(blockerFile, "sub"), AvailableFunc: func() bool { return false }}
	assert.Error(t, laBadDir.Install(ctx, ServiceSpec{ID: "com.test.mkdir", Executable: "/bin/true"}))

	// CleanupLegacy returns error when BaseDir is a regular file.
	laFileDir := &LaunchdAdapter{BaseDir: blockerFile, AvailableFunc: func() bool { return false }}
	_, err := laFileDir.CleanupLegacy(ctx, []string{"com.test.x"})
	assert.Error(t, err)

	// WriteFile & Remove error when plist target is a non-empty directory.
	plistAsDir := filepath.Join(root, "com.test.isdir.plist")
	require.NoError(t, fileutil.MkdirAll(plistAsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(plistAsDir, "child"), []byte("1"), paths.FilePerm644))
	assert.Error(t, la.Install(ctx, ServiceSpec{ID: "com.test.isdir", Executable: "/bin/true"}))
	assert.Error(t, la.Uninstall(ctx, "com.test.isdir"))

	// Restart tolerates Stop failure and proceeds to Start.
	id := "com.test.restart"
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, id+".plist"), []byte("<plist/>"), paths.FilePerm644))
	laRestart := &LaunchdAdapter{
		BaseDir:       root,
		AvailableFunc: func() bool { return true },
		CommandRunner: mockCommandRunner(t, func(name string, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "kill") || strings.Contains(joined, "stop") {
				return "stop err", errors.New("stop err")
			}
			return "", nil
		}),
	}
	require.NoError(t, laRestart.Restart(ctx, id))
}

func TestSystemdBoundary_EmptyHomeAndFilesystemErrors(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HOME", "")

	sa := &SystemdAdapter{UserMode: true, AvailableFunc: func() bool { return true }}
	_, err := sa.getDir()
	assert.Error(t, err)
	assert.Error(t, sa.Install(ctx, ServiceSpec{ID: "nohome-svc", Executable: "/bin/true"}))
	_, err = sa.CleanupLegacy(ctx, []string{"nohome-svc"})
	assert.Error(t, err)
}

func TestSystemdBoundary_InstallUninstallCleanupAndBestEffort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	blockerFile := filepath.Join(root, "blocker")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644))

	// MkdirAll error when UnitDir is nested under a regular file.
	saBadDir := &SystemdAdapter{UnitDir: filepath.Join(blockerFile, "sub"), UserMode: true, AvailableFunc: func() bool { return false }}
	assert.Error(t, saBadDir.Install(ctx, ServiceSpec{ID: "bad-mkdir", Executable: "/bin/true"}))

	// CleanupLegacy returns error when UnitDir is a regular file.
	saFileDir := &SystemdAdapter{UnitDir: blockerFile, UserMode: true, AvailableFunc: func() bool { return false }}
	_, err := saFileDir.CleanupLegacy(ctx, []string{"x"})
	assert.Error(t, err)

	// WriteFile & Remove error when unit target is a non-empty directory.
	unitAsDir := filepath.Join(root, "isdir.service")
	require.NoError(t, fileutil.MkdirAll(unitAsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(unitAsDir, "child"), []byte("1"), paths.FilePerm644))
	sa := &SystemdAdapter{UnitDir: root, UserMode: true, AvailableFunc: func() bool { return false }}
	assert.Error(t, sa.Install(ctx, ServiceSpec{ID: "isdir", Executable: "/bin/true"}))
	assert.Error(t, sa.Uninstall(ctx, "isdir"))

	// runSystemctlBestEffort error branch + CleanupLegacy skips dirs and non-service files.
	cleanDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(cleanDir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cleanDir, "notes.txt"), []byte("hi"), paths.FilePerm644))
	saErr := &SystemdAdapter{
		UnitDir:       cleanDir,
		UserMode:      true,
		AvailableFunc: func() bool { return true },
		CommandRunner: mockCommandRunner(t, func(name string, args ...string) (string, error) {
			return "systemctl fail", errors.New("systemctl fail")
		}),
	}
	require.NoError(t, saErr.Install(ctx, ServiceSpec{ID: "best-effort-svc", Executable: "/bin/true"}))
	cleaned, err := saErr.CleanupLegacy(ctx, []string{"best-effort-svc"})
	require.NoError(t, err)
	assert.Equal(t, []string{"best-effort-svc"}, cleaned)
}

func TestSupervisorAndMockBoundary_ExitDoneRestartAndInvalidSpec(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// MockAdapter.Install rejects invalid spec.
	mock := NewMockAdapter("mock-boundary", true)
	assert.ErrorIs(t, mock.Install(ctx, ServiceSpec{}), ErrInvalidSpec)

	// Supervisor: fast-exiting process triggers wait goroutine self-cleanup (current == proc).
	sup := NewSupervisorAdapter()
	fastSpec := ServiceSpec{ID: "fast.exit", Executable: "/bin/sh", Arguments: []string{"-c", "exit 0"}}
	require.NoError(t, sup.Install(ctx, fastSpec))

	// Restart while stopped logs ErrServiceNotRunning and starts process cleanly.
	require.NoError(t, sup.Restart(ctx, fastSpec.ID))
	sup.mu.RLock()
	proc := sup.processes[fastSpec.ID]
	sup.mu.RUnlock()
	if proc != nil {
		<-proc.done
	}
	require.Eventually(t, func() bool {
		sup.mu.RLock()
		_, stillPresent := sup.processes[fastSpec.ID]
		sup.mu.RUnlock()
		return !stillPresent
	}, 2*time.Second, 10*time.Millisecond)

	// Closed done channel in processes map hits Status done branch and startLocked stale-proc cleanup.
	closedCh := make(chan struct{})
	close(closedCh)
	sup.mu.Lock()
	sup.processes[fastSpec.ID] = &supervisedProc{pid: 999999, done: closedCh, cancel: func() {}}
	sup.mu.Unlock()

	st, err := sup.Status(ctx, fastSpec.ID)
	require.NoError(t, err)
	assert.Equal(t, StateStopped, st.State)

	require.NoError(t, sup.Start(ctx, fastSpec.ID))
	sup.mu.RLock()
	proc2 := sup.processes[fastSpec.ID]
	sup.mu.RUnlock()
	if proc2 != nil {
		<-proc2.done
		// Re-register already-exited *os.Process so Signal(SIGTERM) exercises error-log path safely.
		sup.mu.Lock()
		sup.processes[fastSpec.ID] = proc2
		sup.mu.Unlock()
		require.NoError(t, sup.Stop(ctx, fastSpec.ID))
	}
}
