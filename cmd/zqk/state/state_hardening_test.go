package state

import (
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateRunes_UTF8Safe(t *testing.T) {
	t.Parallel()

	multiByte := "αβγδεζηθικλμνξοπρστυφχψω"
	out := truncateRunes(multiByte, 10)
	assert.True(t, utf8.ValidString(out))
	assert.Equal(t, 10, len([]rune(out)))
	assert.True(t, strings.HasSuffix(out, "..."))

	assert.Equal(t, "", truncateRunes("hello", 0))
	assert.Equal(t, "αβ", truncateRunes("αβγδ", 2))
	assert.Equal(t, "short", truncateRunes("short", 10))
}

func TestFormatEventBadge_UTF8Safe(t *testing.T) {
	t.Parallel()

	badge := FormatEventBadge("🚀🔥🎯⚡🌟✨🎉🎊🎈")
	assert.True(t, utf8.ValidString(badge))
	assert.True(t, strings.HasPrefix(badge, "⚡ "))
}

func TestBuildDashboardView_DeterministicAndValidUTF8(t *testing.T) {
	t.Parallel()

	mutations := []JournalMutation{
		{ID: "1", ObjectRef: "BLI-001", CreatedBy: "zebra-agent", ChangeType: "create", DiffSummary: "日本語テスト"},
		{ID: "2", ObjectRef: "GOAL-001", CreatedBy: "alpha-agent", ChangeType: "update", DiffSummary: "second"},
		{ID: "3", ObjectRef: "REQ-001", CreatedBy: "middle-agent", ChangeType: "update", DiffSummary: "third"},
		{ID: "4", ObjectRef: "CRIT-001", CreatedBy: "beta-agent", ChangeType: "update", DiffSummary: "fourth"},
	}

	first := BuildDashboardView("/tmp/proj", mutations)
	assert.True(t, utf8.ValidString(first))
	for i := 0; i < 10; i++ {
		assert.Equal(t, first, BuildDashboardView("/tmp/proj", mutations))
	}
}

func TestFormatTSDBTelemetryText_NilAndUTF8AndNaN(t *testing.T) {
	t.Parallel()

	// Nil telemetry must not panic
	out := FormatTSDBTelemetryText(nil, "")
	assert.Contains(t, out, "TSDB")

	// Multi-byte command/job IDs must remain valid UTF-8 after truncation
	telem := &TSDBTelemetry{
		TopCommands: []TSDBCommandMetric{
			{Command: strings.Repeat("命", 50), Invocations: 3, AvgLatencyMs: math.NaN()},
		},
		JobSummaries: []TSDBJobSummary{
			{JobID: strings.Repeat("任", 40), Executions: 2, AvgDurationMs: math.Inf(1), MinDurationMs: -5, MaxDurationMs: math.Inf(-1)},
		},
	}
	rendered := FormatTSDBTelemetryText(telem, "24h")
	assert.True(t, utf8.ValidString(rendered))
	assert.NotContains(t, rendered, "NaN")
	assert.NotContains(t, rendered, "+Inf")
	assert.Equal(t, "0.00ms", formatDurationMs(math.NaN()))
	assert.Equal(t, "0.00ms", formatDurationMs(math.Inf(1)))
	assert.Equal(t, "0.00ms", formatDurationMs(-1.5))
}
