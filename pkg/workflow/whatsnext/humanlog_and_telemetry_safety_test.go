package whatsnext

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseHumanLogClusters_BlankRootAndSymlinkIgnored(t *testing.T) {
	t.Parallel()

	assert.Empty(t, ParseHumanLogClusters("").Errors)
	assert.Empty(t, ParseHumanLogClusters("   ").Warns)

	tmpDir := t.TempDir()
	logsDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.MkdirAll(logsDir, paths.DirPerm755))

	outsideLog := filepath.Join(tmpDir, "outside.log")
	require.NoError(t, fileutil.WriteFile(outsideLog, []byte("2026-01-01T00:00:00Z [error] secret failure\n"), paths.FilePerm600))

	linkPath := filepath.Join(logsDir, paths.LogEventsPrefix+"human.log")
	require.NoError(t, os.Symlink(outsideLog, linkPath))

	clusters := ParseHumanLogClusters(tmpDir)
	assert.Empty(t, clusters.Errors)
	assert.Empty(t, clusters.Warns)
}

func TestNormalizeHumanLogMessage_UTF8SafeTruncation(t *testing.T) {
	t.Parallel()

	// 150 multi-byte runes (3 bytes each) would be split mid-rune by byte slicing.
	longUTF8 := strings.Repeat("語", 150)
	got := normalizeHumanLogMessage(longUTF8)
	assert.True(t, utf8.ValidString(got), "truncated message must remain valid UTF-8")
	assert.Equal(t, maxHumanLogMsgRunes, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, humanLogTruncateEllipsis))
}

func TestPipelineTelemetrySummary_ValidateRejectsInvalidMetrics(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		summary PipelineTelemetrySummary
	}{
		{name: "negative jobs", summary: PipelineTelemetrySummary{TotalJobs: -1}},
		{name: "negative steps", summary: PipelineTelemetrySummary{TotalSteps: -2}},
		{name: "negative failed steps", summary: PipelineTelemetrySummary{FailedSteps: -1}},
		{name: "NaN throughput", summary: PipelineTelemetrySummary{ThroughputPerMinute: math.NaN()}},
		{name: "Inf throughput", summary: PipelineTelemetrySummary{ThroughputPerMinute: math.Inf(1)}},
		{name: "negative throughput", summary: PipelineTelemetrySummary{ThroughputPerMinute: -0.5}},
		{name: "NaN convergence", summary: PipelineTelemetrySummary{ConvergenceScore: math.NaN()}},
		{name: "Inf convergence", summary: PipelineTelemetrySummary{ConvergenceScore: math.Inf(-1)}},
		{name: "negative convergence", summary: PipelineTelemetrySummary{ConvergenceScore: -1.0}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorIs(t, tc.summary.Validate(), ErrInvalidTelemetryMetric)
		})
	}
}

func TestPipelineTelemetry_SymlinkRejectedAndAtomic0600(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	stateDir := paths.StateDirPath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))

	outside := filepath.Join(tmpDir, "outside.json")
	require.NoError(t, fileutil.WriteFile(outside, []byte(`{"run_id":"outside","status":"passed"}`), paths.FilePerm600))

	targetPath := filepath.Join(stateDir, PipelineTelemetryFileName)
	require.NoError(t, os.Symlink(outside, targetPath))

	loaded, err := LoadPipelineTelemetrySummary(tmpDir)
	assert.Error(t, err)
	assert.Nil(t, loaded)

	err = IngestPipelineTelemetry(tmpDir, &PipelineTelemetrySummary{
		RunID:  "run-1",
		Status: StatusPassed,
	})
	assert.Error(t, err)

	// Remove symlink and verify atomic write creates a 0600 regular file.
	require.NoError(t, os.Remove(targetPath))
	require.NoError(t, IngestPipelineTelemetry(tmpDir, &PipelineTelemetrySummary{
		RunID:  "run-2",
		Status: StatusPassed,
	}))

	info, err := fileutil.Lstat(targetPath)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())
}
