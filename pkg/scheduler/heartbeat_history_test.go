package scheduler

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAnalyzeHeartbeatGaps_ThreeFoldProof(t *testing.T) {
	// 1. Negative Adversarial Boundary: empty project root errors; missing history file is non-fatal.
	_, err := AnalyzeHeartbeatGaps("", HeartbeatGapOptions{})
	require.Error(t, err)

	root := t.TempDir()
	missingReport, err := AnalyzeHeartbeatGaps(root, HeartbeatGapOptions{})
	require.NoError(t, err)
	assert.False(t, missingReport.Exists)
	assert.False(t, missingReport.HasGapOverThreshold)
	assert.Equal(t, 0, missingReport.SamplesCount)
	assert.Equal(t, 0, missingReport.GapCount)

	// 2. Operational Dynamic Proof: writeKeepAlive appends to heartbeat_history.jsonl,
	//    and a >1h gap within 14d is detected.
	require.NoError(t, writeKeepAlive(root))
	historyPath := GetHeartbeatHistoryFilePath(root)
	require.FileExists(t, historyPath)

	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	lines := "" +
		`{"ts":"2026-12-10T00:00:00Z","pid":1}` + "\n" + // outside 14d window
		`not-valid-json` + "\n" + // malformed line
		`{"ts":"2026-12-20T10:00:00Z","pid":2}` + "\n" +
		`{"ts":"2026-12-20T10:05:00Z","pid":2}` + "\n" +
		`{"ts":"2026-12-20T12:30:00Z","pid":2}` + "\n" + // 2h25m gap (>1h)
		`{"ts":"2026-12-30T17:55:00Z","pid":3}` + "\n" // huge gap between Dec 20 and Dec 30
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(historyPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(historyPath, []byte(lines), paths.FilePerm644))

	report, err := AnalyzeHeartbeatGaps(root, HeartbeatGapOptions{
		Window: 14 * 24 * time.Hour,
		MinGap: time.Hour,
		Now:    now,
	})
	require.NoError(t, err)
	assert.True(t, report.Exists)
	assert.Equal(t, 4, report.SamplesCount)
	assert.Equal(t, 1, report.MalformedLines)
	assert.True(t, report.HasGapOverThreshold)
	assert.Equal(t, 2, report.GapCount)
	assert.GreaterOrEqual(t, report.MaxGapSeconds, int64(9*24*3600))
	assert.Equal(t, "2026-12-20T10:05:00Z", report.Gaps[0].Start)
	assert.Equal(t, "2026-12-20T12:30:00Z", report.Gaps[0].End)
}
