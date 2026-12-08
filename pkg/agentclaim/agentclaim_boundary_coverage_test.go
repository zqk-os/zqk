package agentclaim

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSeatHeartbeatAndTimer_ErrorAndNilBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// Empty projectRoot / seatID guards
	require.NoError(t, ClearSeatHeartbeat("", "seat-1"))
	require.NoError(t, ClearSeatHeartbeat(tmpDir, "   "))

	got, err := LoadSeatHeartbeat("", "seat-1")
	require.NoError(t, err)
	assert.Nil(t, got)
	got, err = LoadSeatHeartbeat(tmpDir, "")
	require.NoError(t, err)
	assert.Nil(t, got)

	// Nil timer guards
	require.Error(t, RearmSeatHeartbeat(tmpDir, nil, time.Minute))
	require.Error(t, writeSeatHeartbeat(tmpDir, nil))
	require.Error(t, Rearm(tmpDir, nil, time.Minute))

	// writeTimerJSON parent dir blocked by a regular file
	blocker := filepath.Join(tmpDir, "blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), 0o600))
	require.Error(t, writeTimerJSON(filepath.Join(blocker, "timer.json"), &CheckinTimer{TaskID: "ATK-1"}))

	// removeTimerFile error on non-empty directory
	nonEmptyDir := filepath.Join(tmpDir, "nonempty")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("1"), 0o600))
	require.Error(t, removeTimerFile(nonEmptyDir))

	// LoadCheckinFile error on directory and malformed JSON
	_, err = LoadCheckinFile(nonEmptyDir)
	require.Error(t, err)
	badJSON := filepath.Join(tmpDir, "bad.json")
	require.NoError(t, fileutil.WriteFile(badJSON, []byte("{not-json"), 0o600))
	_, err = LoadCheckinFile(badJSON)
	require.Error(t, err)

	// LoadCheckin empty args
	got, err = LoadCheckin("", "ATK-1")
	require.NoError(t, err)
	assert.Nil(t, got)
	got, err = LoadCheckin(tmpDir, "")
	require.NoError(t, err)
	assert.Nil(t, got)

	// updateCheckinTimer load error propagation
	boom := errors.New("load failed")
	err = updateCheckinTimer(
		func() (*CheckinTimer, error) { return nil, boom },
		func(*CheckinTimer, time.Time) {},
		func(*CheckinTimer) error { return nil },
	)
	require.ErrorIs(t, err, boom)
}

func TestCheckinTimerExpired_AndGateHelpers(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	var nilTimer *CheckinTimer
	assert.False(t, nilTimer.Expired(now))
	assert.True(t, (&CheckinTimer{EvictedAt: now.Format(time.RFC3339)}).Expired(now))
	assert.True(t, (&CheckinTimer{ExpiresAt: "not-a-timestamp"}).Expired(now))
	assert.False(t, (&CheckinTimer{ExpiresAt: now.Add(time.Hour).Format(time.RFC3339)}).Expired(now))
	assert.True(t, (&CheckinTimer{ExpiresAt: now.Add(-time.Hour).Format(time.RFC3339)}).Expired(now))

	assert.True(t, containsFold([]string{"ATK-1", "ATK-2"}, "atk-2"))
	assert.False(t, containsFold([]string{"ATK-1"}, "ATK-9"))
	assert.Equal(t, "anonymous", sanitizeClaimant("   "))
	assert.Equal(t, "seat_a_b", sanitizeClaimant("seat/a:b"))
}
