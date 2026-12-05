package singleton

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestErrDaemonAlreadyRunning_Error(t *testing.T) {
	withPID := &ErrDaemonAlreadyRunning{DaemonName: "scheduler", ProjectRoot: "/tmp/proj", PID: 1234}
	assert.Contains(t, withPID.Error(), "PID: 1234")
	assert.Contains(t, withPID.Error(), "scheduler")

	withoutPID := &ErrDaemonAlreadyRunning{DaemonName: "ambient", ProjectRoot: "/tmp/proj", PID: 0}
	assert.NotContains(t, withoutPID.Error(), "PID:")
	assert.Contains(t, withoutPID.Error(), "ambient")
}

func TestIsForeignLockFile_AndReadLockMetadata(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	// Missing file returns error
	foreign, meta, err := IsForeignLockFile(filepath.Join(dirA, "missing.lock"), dirA)
	require.Error(t, err)
	assert.False(t, foreign)
	assert.Nil(t, meta)

	// Lock owned by dirA is local to dirA and foreign to dirB
	lock, err := AcquireDaemonLock(dirA, "scheduler")
	require.NoError(t, err)
	defer func() { _ = lock.Release() }()

	foreignA, metaA, err := IsForeignLockFile(lock.LockPath, dirA)
	require.NoError(t, err)
	assert.False(t, foreignA)
	require.NotNil(t, metaA)
	assert.Equal(t, "scheduler", metaA.DaemonName)

	foreignB, metaB, err := IsForeignLockFile(lock.LockPath, dirB)
	require.NoError(t, err)
	assert.True(t, foreignB)
	require.NotNil(t, metaB)
}

func TestDaemonLock_ReleaseNilAndDoubleRelease(t *testing.T) {
	var nilLock *DaemonLock
	assert.NoError(t, nilLock.Release())

	root := t.TempDir()
	lock, err := AcquireDaemonLock(root, "ambient")
	require.NoError(t, err)
	require.NoError(t, lock.Release())
	// Second release is a safe no-op
	assert.NoError(t, lock.Release())
}

func TestIsDaemonRunning_EdgeCases(t *testing.T) {
	// Empty arguments return false, 0, nil
	running, pid, err := IsDaemonRunning("", "scheduler")
	require.NoError(t, err)
	assert.False(t, running)
	assert.Equal(t, 0, pid)

	running, pid, err = IsDaemonRunning(t.TempDir(), "")
	require.NoError(t, err)
	assert.False(t, running)
	assert.Equal(t, 0, pid)

	// Missing lock file
	root := t.TempDir()
	running, pid, err = IsDaemonRunning(root, "steward")
	require.NoError(t, err)
	assert.False(t, running)
	assert.Equal(t, 0, pid)

	// Stale unlocked lock file on disk
	lockPath := LockFilePath(root, "steward")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(lockPath), 0o755))
	require.NoError(t, fileutil.WriteFile(lockPath, []byte("pid=99999\ndaemon=steward\n"), 0o644))
	running, pid, err = IsDaemonRunning(root, "steward")
	require.NoError(t, err)
	assert.False(t, running)
	assert.Equal(t, 0, pid)
}

func TestRunGuarded_ErrorPropagationAndContention(t *testing.T) {
	root := t.TempDir()
	sentinel := errors.New("boom")

	err := RunGuarded(root, "steward", func() error {
		// While held, a nested RunGuarded must fail with contention
		innerErr := RunGuarded(root, "steward", func() error { return nil })
		require.Error(t, innerErr)
		assert.Contains(t, innerErr.Error(), "acquire steward daemon lock")
		return sentinel
	})
	assert.ErrorIs(t, err, sentinel)

	// After RunGuarded returns, lock is released and re-acquirable
	err = RunGuarded(root, "steward", func() error { return nil })
	assert.NoError(t, err)
}
