package policyinterrupt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestWALFixture(t *testing.T) (root, past, future string) {
	t.Helper()
	now := time.Now().UTC()
	return t.TempDir(), now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)
}

func TestPolicyInterruptWAL_ErrorAndCompactionBoundaries(t *testing.T) {
	// Empty project root fails closed across all WAL entrypoints.
	require.Error(t, AppendInterrupt("", InterruptRecord{DedupeKey: "k1"}))
	require.Error(t, AppendAck("", AckRecord{DedupeKey: "k1"}))
	_, err := LoadAcksIncremental("")
	require.Error(t, err)
	require.Error(t, CompactAckWAL(""))
	_, err = LoadCriticalUnacked("", nil, 5)
	require.Error(t, err)
	_, err = LoadLatestCriticalUnacked("", nil)
	require.Error(t, err)

	// Blocking regular file at .zqk triggers fail-closed WAL open errors.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file")))
	require.Error(t, AppendInterrupt(blockedRoot, InterruptRecord{DedupeKey: "k1"}))
	require.Error(t, AppendAck(blockedRoot, AckRecord{DedupeKey: "k1"}))
	_, err = LoadAcksIncremental(blockedRoot)
	require.Error(t, err)
	require.Error(t, CompactAckWAL(blockedRoot))

	// Compaction on empty WAL succeeds cleanly with zero records.
	emptyRoot := t.TempDir()
	require.NoError(t, CompactAckWAL(emptyRoot))

	// CompactAckWAL drops expired acks, keeps latest per (profile, dedupe_key), and advances checkpoint.
	root, past, future := newTestWALFixture(t)

	require.NoError(t, AppendAck(root, AckRecord{DedupeKey: "live-key", AckedBy: "agent-1", ExpiresAtRFC3339: future}))
	require.NoError(t, AppendAck(root, AckRecord{DedupeKey: "live-key", AckedBy: "agent-2", ExpiresAtRFC3339: future}))
	require.NoError(t, AppendAck(root, AckRecord{DedupeKey: "expired-key", AckedBy: "agent-1", ExpiresAtRFC3339: past}))

	acksBefore, err := LoadAcksIncremental(root)
	require.NoError(t, err)
	assert.Contains(t, acksBefore, ackKey(defaultPolicyProfile, "live-key"))
	assert.Equal(t, "agent-2", acksBefore[ackKey(defaultPolicyProfile, "live-key")].AckedBy)
	assert.NotContains(t, acksBefore, ackKey(defaultPolicyProfile, "expired-key"))

	require.NoError(t, CompactAckWAL(root))

	// LoadAcksIncremental after compaction exercises LastCompactedSeq > LastReplayedSeq clamp.
	acksAfter, err := LoadAcksIncremental(root)
	require.NoError(t, err)
	require.Len(t, acksAfter, 1)
	assert.Equal(t, "agent-2", acksAfter[ackKey(defaultPolicyProfile, "live-key")].AckedBy)
}

func TestPolicyInterruptCriticalUnacked_LimitAndEligibilityBoundaries(t *testing.T) {
	t.Parallel()

	root, past, future := newTestWALFixture(t)

	// Append mixed records: non-critical, ack not required, expired, acked, and three eligible criticals.
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityHigh, AckRequired: true, DedupeKey: "warn-1"}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: false, DedupeKey: "no-ack"}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "expired-crit", ExpiresAtRFC3339: past}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "acked-crit", ExpiresAtRFC3339: future}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "crit-1", ExpiresAtRFC3339: future}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "crit-2", ExpiresAtRFC3339: future}))
	require.NoError(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "crit-3", ExpiresAtRFC3339: future}))

	require.NoError(t, AppendAck(root, AckRecord{DedupeKey: "acked-crit", AckedBy: "peer-agent-1"}))
	acks, err := LoadAcksIncremental(root)
	require.NoError(t, err)

	// Limit truncation returns only the 2 most recent eligible critical records in descending seq order.
	topTwo, err := LoadCriticalUnacked(root, acks, 2)
	require.NoError(t, err)
	require.Len(t, topTwo, 2)
	assert.Equal(t, "crit-3", topTwo[0].DedupeKey)
	assert.Equal(t, "crit-2", topTwo[1].DedupeKey)

	// Latest critical unacked matches crit-3.
	latest, err := LoadLatestCriticalUnacked(root, acks)
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, "crit-3", latest.DedupeKey)

	// Direct eligibility boundary check for empty dedupe key, malformed expiry, and default profile fill.
	emptyKeyRec := &InterruptRecord{Severity: SeverityCritical, AckRequired: true}
	assert.False(t, isCriticalUnackedEligible(emptyKeyRec, acks, time.Now().UTC()))
	assert.Equal(t, defaultPolicyProfile, emptyKeyRec.Profile)
	malformedExpiryRec := &InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "bad-exp", ExpiresAtRFC3339: "not-a-timestamp"}
	assert.True(t, isCriticalUnackedEligible(malformedExpiryRec, acks, time.Now().UTC()))

	// Oversized records fail closed in AppendInterrupt and AppendAck.
	huge := strings.Repeat("x", maxWALLineSize+128)
	require.Error(t, AppendInterrupt(root, InterruptRecord{Severity: SeverityCritical, AckRequired: true, DedupeKey: "big", Message: huge}))
	require.Error(t, AppendAck(root, AckRecord{DedupeKey: "big", Reason: huge}))

	// CompactAckWAL fails closed when tmp destination is a directory or checkpoint target is blocked.
	tmpBlockRoot := t.TempDir()
	require.NoError(t, AppendAck(tmpBlockRoot, AckRecord{DedupeKey: "k1", AckedBy: "a1"}))
	walDir := filepath.Join(tmpBlockRoot, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(walDir, policyInterruptAckWALFileName+tmpFileSuffix), paths.DirPerm755))
	require.Error(t, CompactAckWAL(tmpBlockRoot))

	ckBlockRoot := t.TempDir()
	require.NoError(t, AppendAck(ckBlockRoot, AckRecord{DedupeKey: "k1", AckedBy: "a1"}))
	ckWalDir := filepath.Join(ckBlockRoot, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(ckWalDir, policyInterruptAckWALFileName+policyInterruptWALCheckpointExt), paths.DirPerm755))
	require.Error(t, CompactAckWAL(ckBlockRoot))
	_, err = LoadAcksIncremental(ckBlockRoot)
	require.Error(t, err)
}

func TestPolicyInterruptWAL_ReplayAndRenameFailureSeams(t *testing.T) {
	// Write-only WAL (0200) allows newWAL O_WRONLY|O_APPEND while failing ReplayFrom O_RDONLY.
	if os.Geteuid() != 0 {
		root := t.TempDir()
		require.NoError(t, AppendAck(root, AckRecord{DedupeKey: "k1", AckedBy: "a1"}))
		ackPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, policyInterruptAckWALFileName)
		require.NoError(t, os.Chmod(ackPath, 0o200))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(ackPath, 0o600))
		})
		_, err := LoadAcksIncremental(root)
		require.Error(t, err)
	}

	// CompactAckWAL cleans up temp file and returns error when rename fails.
	renameRoot := t.TempDir()
	require.NoError(t, AppendAck(renameRoot, AckRecord{DedupeKey: "k1", AckedBy: "a1"}))
	origRename := renameWALFn
	t.Cleanup(func() {
		renameWALFn = origRename
	})
	renameErr := errors.New("injected rename failure")
	renameWALFn = func(_, _ string) error { return renameErr }
	err := CompactAckWAL(renameRoot)
	require.ErrorIs(t, err, renameErr)
	tmpPath := filepath.Join(renameRoot, paths.ProjectDataDir, paths.WalDir, policyInterruptAckWALFileName+tmpFileSuffix)
	_, statErr := os.Stat(tmpPath)
	assert.True(t, os.IsNotExist(statErr))

	// LoadAcksIncremental and CompactAckWAL both propagate replay errors fail-closed.
	origReplay := replayAckFn
	t.Cleanup(func() {
		replayAckFn = origReplay
	})
	replayErr := errors.New("injected replay failure")
	replayAckFn = func(string, int64, func([]byte) (*AckRecord, error), func(*AckRecord) error) error {
		return replayErr
	}
	_, err = LoadAcksIncremental(renameRoot)
	require.ErrorIs(t, err, replayErr)
	require.ErrorIs(t, CompactAckWAL(renameRoot), replayErr)
	replayAckFn = origReplay

	// CompactAckWAL propagates record marshal errors cleanly and removes temp file.
	origMarshal := marshalAckFn
	t.Cleanup(func() {
		marshalAckFn = origMarshal
	})
	marshalErr := errors.New("injected marshal failure")
	marshalAckFn = func(any) ([]byte, error) { return nil, marshalErr }
	require.ErrorIs(t, CompactAckWAL(renameRoot), marshalErr)
}
