package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubFlagReader struct {
	vals map[string]string
}

func (s stubFlagReader) GetString(name string) (string, error) {
	return s.vals[name], nil
}

func TestContextActivityAndStartTime_Boundaries(t *testing.T) {
	t.Parallel()

	// CheckContextActivity and CheckContextActivityAndFormat handle live and canceled contexts.
	require.NoError(t, CheckContextActivity(context.Background()))
	format, err := CheckContextActivityAndFormat(context.Background(), stubFlagReader{vals: map[string]string{"format": "json"}})
	require.NoError(t, err)
	assert.Equal(t, "json", format)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, CheckContextActivity(canceledCtx), context.Canceled)
	_, err = CheckContextActivityAndFormat(canceledCtx, stubFlagReader{vals: map[string]string{"format": "json"}})
	require.ErrorIs(t, err, context.Canceled)

	// ProcessStartTime fails closed on non-positive or non-existent PIDs and succeeds for current PID.
	assert.Empty(t, ProcessStartTime(0))
	assert.Empty(t, ProcessStartTime(-1))
	assert.Empty(t, ProcessStartTime(99999999))
	assert.NotEmpty(t, ProcessStartTime(os.Getpid()))

	// IsAncestorPID fails closed when descendant PID cannot be resolved.
	assert.False(t, IsAncestorPID(os.Getpid(), 99999999))

	// CanonicalProjectRoot and SameCanonicalProjectRoot handle empty, whitespace, and symlinked roots.
	assert.Empty(t, CanonicalProjectRoot("   "))
	assert.False(t, SameCanonicalProjectRoot("", "/tmp"))
	assert.False(t, SameCanonicalProjectRoot("/tmp", ""))

	root := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "root-link")
	_, err = fileutil.EnsureSymlink(linkRoot, root)
	require.NoError(t, err)
	assert.True(t, SameCanonicalProjectRoot(root, linkRoot))

	// CmdLineBelongsToProjectRoot handles empty tokens and leading KEY=VAL environment prefixes.
	assert.False(t, CmdLineBelongsToProjectRoot("   ", "", "/tmp/proj"))
	assert.False(t, CmdLineBelongsToProjectRoot("FOO=bar BAZ=qux", "", "/tmp/proj"))
	assert.True(t, CmdLineBelongsToProjectRoot("FOO=bar /tmp/proj/bin/zqk daemon run", "daemon", "/tmp/proj"))
}

func TestWakeLeaseLifecycleAndPruning_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// WriteWakeLease rejects empty root, non-positive PID, blocked parent paths, and directory targets.
	_, err := WriteWakeLease("", WakeLease{PID: 100})
	require.Error(t, err)
	_, err = WriteWakeLease(root, WakeLease{PID: 0})
	require.Error(t, err)

	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("blocker")))
	_, err = WriteWakeLease(blockedRoot, WakeLease{PID: 100})
	require.Error(t, err)

	dirTargetRoot := t.TempDir()
	dirLeasePath := paths.WakeLeasePath(dirTargetRoot, 6101)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirLeasePath, "nested"), paths.DirPerm755))
	_, err = WriteWakeLease(dirTargetRoot, WakeLease{PID: 6101})
	require.Error(t, err)
	require.Error(t, RemoveWakeLease(dirTargetRoot, 6101))

	// ReadWakeLease fails closed on missing and malformed JSON files.
	_, err = ReadWakeLease(filepath.Join(root, "missing.json"))
	require.Error(t, err)
	badJSON := filepath.Join(root, "bad.json")
	require.NoError(t, fileutil.WriteStandardFile(badJSON, []byte("{not-json")))
	_, err = ReadWakeLease(badJSON)
	require.Error(t, err)

	// RemoveWakeLease and ListWakeLeases handle empty roots, non-positive PIDs, missing dirs, and file blockers.
	require.NoError(t, RemoveWakeLease("", 10))
	require.NoError(t, RemoveWakeLease(root, 0))
	require.NoError(t, RemoveWakeLease(root, 99999))
	leases, err := ListWakeLeases("")
	require.NoError(t, err)
	assert.Nil(t, leases)
	leases, err = ListWakeLeases(root)
	require.NoError(t, err)
	assert.Nil(t, leases)

	fileDirRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(paths.WakeLeasesDir(fileDirRoot)), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(paths.WakeLeasesDir(fileDirRoot), []byte("not-a-dir")))
	_, err = ListWakeLeases(fileDirRoot)
	require.Error(t, err)

	// ListWakeLeases skips subdirectories, non-json files, corrupt json, and zero-PID json.
	leaseDir := paths.WakeLeasesDir(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(leaseDir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(leaseDir, "readme.txt"), []byte("skip")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(leaseDir, "corrupt.json"), []byte("{bad")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(leaseDir, "zero.json"), []byte(`{"pid":0}`)))

	leasePath, err := WriteWakeLease(root, WakeLease{
		PID:            4242,
		ConversationID: "conv-1",
		StartTime:      "Mon Dec 23 14:00:00 2026",
	})
	require.NoError(t, err)
	assert.True(t, fileutil.Exists(leasePath))

	listed, err := ListWakeLeases(root)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, 4242, listed[0].PID)
	assert.NotEmpty(t, listed[0].StartedAt)
	assert.NotEmpty(t, listed[0].ExpiresAt)
}

func TestWakeLeaseExpiryAndActiveConversation_Boundaries(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	// IsLeaseExpired covers empty, malformed, RFC3339, RFC3339Nano, past, and future timestamps.
	assert.True(t, IsLeaseExpired(WakeLease{}, now))
	assert.True(t, IsLeaseExpired(WakeLease{ExpiresAt: "not-a-timestamp"}, now))
	assert.True(t, IsLeaseExpired(WakeLease{ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)}, now))
	assert.False(t, IsLeaseExpired(WakeLease{ExpiresAt: now.Add(time.Minute).Format(time.RFC3339)}, now))
	assert.False(t, IsLeaseExpired(WakeLease{ExpiresAt: now.Add(time.Minute).Format(time.RFC3339Nano)}, now))

	// ActiveConversationLease returns false on empty root/conversation, empty dir, expired, dead, and PID-recycled leases.
	_, ok := ActiveConversationLease("", "conv-a", now, nil, nil)
	assert.False(t, ok)
	emptyRoot := t.TempDir()
	_, ok = ActiveConversationLease(emptyRoot, "", now, nil, nil)
	assert.False(t, ok)
	_, ok = ActiveConversationLease(emptyRoot, "conv-missing", now, func(int) bool { return true }, nil)
	assert.False(t, ok)

	root := t.TempDir()
	_, err := WriteWakeLease(root, WakeLease{PID: 5001, ConversationID: "conv-dead", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)})
	require.NoError(t, err)
	_, ok = ActiveConversationLease(root, "conv-dead", now, func(int) bool { return false }, nil)
	assert.False(t, ok)
	assert.False(t, fileutil.Exists(paths.WakeLeasePath(root, 5001)))

	_, err = WriteWakeLease(root, WakeLease{PID: 5002, ConversationID: "conv-recycled", StartTime: "2026-12-23T10:00:00Z", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)})
	require.NoError(t, err)
	_, ok = ActiveConversationLease(root, "conv-recycled", now, func(int) bool { return true }, func(int) string { return "2026-12-23T12:00:00Z" })
	assert.False(t, ok)
	assert.False(t, fileutil.Exists(paths.WakeLeasePath(root, 5002)))

	_, err = WriteWakeLease(root, WakeLease{PID: 5004, ConversationID: "conv-expired", StartTime: "2026-12-23T10:00:00Z", ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)})
	require.NoError(t, err)
	_, ok = ActiveConversationLease(root, "conv-expired", now, func(int) bool { return true }, func(int) string { return "2026-12-23T10:00:00Z" })
	assert.False(t, ok)

	_, err = WriteWakeLease(root, WakeLease{PID: 5003, ConversationID: "conv-live", StartTime: "2026-12-23T10:00:00Z", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)})
	require.NoError(t, err)
	got, ok := ActiveConversationLease(root, "conv-live", now, func(int) bool { return true }, func(int) string { return "2026-12-23T10:00:00Z" })
	assert.True(t, ok)
	require.NotNil(t, got)
	assert.Equal(t, 5003, got.PID)
}
