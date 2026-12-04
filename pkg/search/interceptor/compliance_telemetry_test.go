package interceptor

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDetectZgrepCompliant(t *testing.T) {
	t.Parallel()

	assert.True(t, DetectZgrepCompliant(`zgrep "HandleRequest" pkg/`))
	assert.True(t, DetectZgrepCompliant(`./bin/zqk grep --ast --kind struct pkg/`))
	assert.True(t, DetectZgrepCompliant(`zqk grep "foo" --max-tokens 2000 -f json`))
	assert.False(t, DetectZgrepCompliant(`grep -rn "HandleRequest" pkg/`))
	assert.False(t, DetectZgrepCompliant(`find . -name "*.go"`))
	assert.False(t, DetectZgrepCompliant(``))
}

func TestDetectRawFindNonCompliance(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Repo-scoped find triggers steering nudge
	hit, nudge := DetectRawFindNonCompliance(`find pkg/ -name "*.go"`, root)
	assert.True(t, hit)
	assert.Contains(t, nudge, "GH-1220")
	assert.Contains(t, nudge, "--max-tokens 2000")

	hitDot, nudgeDot := DetectRawFindNonCompliance(`find . -type f`, root)
	assert.True(t, hitDot)
	assert.NotEmpty(t, nudgeDot)

	// External /tmp find bypasses
	hitTmp, nudgeTmp := DetectRawFindNonCompliance(`find /tmp/scratch -name "*.log"`, root)
	assert.False(t, hitTmp)
	assert.Empty(t, nudgeTmp)

	// Non-find command bypasses
	hitOther, _ := DetectRawFindNonCompliance(`git status -sb`, root)
	assert.False(t, hitOther)
}

func TestRecordAndSummarizeCompliance_Concurrent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("compliance_test_writer", "concurrent compliance telemetry write").StartSimple(func() {
			defer wg.Done()
			ev := ComplianceEvent{
				Kind:                 ComplianceKindZgrep,
				Tool:                 "zgrep",
				Compliant:            idx%2 == 0,
				CommandLine:          `zgrep "Foo" pkg/`,
				EstimatedTokensSaved: 6000,
			}
			if !ev.Compliant {
				ev.Kind = ComplianceKindRawSearchIntercepted
				ev.Tool = "grep"
			}
			require.NoError(t, RecordComplianceEvent(root, ev))
		})
	}
	wg.Wait()

	summary, err := SummarizeCompliance(root)
	require.NoError(t, err)
	assert.Equal(t, 6, summary.TotalSearchInvocations)
	assert.Equal(t, 3, summary.ZgrepCompliantCount)
	assert.Equal(t, 3, summary.RawSearchNonCompliantCount)
	assert.InDelta(t, 50.0, summary.ComplianceRatioPct, 0.01)
	assert.Equal(t, 36000, summary.EstimatedTokensSaved)
}

func TestEvaluateComplianceSteering(t *testing.T) {
	t.Parallel()

	// Empty project returns nil (zero noise).
	emptyRoot := t.TempDir()
	assert.Nil(t, EvaluateComplianceSteering(emptyRoot, 24*time.Hour, 80.0))
	assert.Nil(t, EvaluateComplianceSteering("", 24*time.Hour, 80.0))

	// Old non-compliant event outside rolling window is excluded.
	windowRoot := t.TempDir()
	oldTS := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	require.NoError(t, RecordComplianceEvent(windowRoot, ComplianceEvent{
		Timestamp:   oldTS,
		Kind:        ComplianceKindRawSearchIntercepted,
		Tool:        "grep",
		Compliant:   false,
		CommandLine: `grep -rn "old" pkg/`,
	}))
	assert.Nil(t, EvaluateComplianceSteering(windowRoot, 24*time.Hour, 80.0))

	// 100% compliant recent traffic produces signal with NonCompliant=false and no SteeringCue.
	require.NoError(t, RecordComplianceEvent(windowRoot, ComplianceEvent{
		Kind:                 ComplianceKindZgrep,
		Tool:                 "zgrep",
		Compliant:            true,
		CommandLine:          `zgrep --ast "Foo" pkg/`,
		EstimatedTokensSaved: 6000,
	}))
	sigOK := EvaluateComplianceSteering(windowRoot, 24*time.Hour, 80.0)
	require.NotNil(t, sigOK)
	assert.Equal(t, "24h", sigOK.Window)
	assert.False(t, sigOK.NonCompliant)
	assert.Empty(t, sigOK.SteeringCue)
	assert.Equal(t, 1, sigOK.Summary.TotalSearchInvocations)
	assert.InDelta(t, 100.0, sigOK.Summary.ComplianceRatioPct, 0.01)

	// Adding raw non-compliant search drops ratio to 50% (<80%) and triggers SteeringCue.
	require.NoError(t, RecordComplianceEvent(windowRoot, ComplianceEvent{
		Kind:        ComplianceKindRawFindNudge,
		Tool:        "find",
		Compliant:   false,
		CommandLine: `find pkg/ -name "*.go"`,
	}))
	sigLow := EvaluateComplianceSteering(windowRoot, 24*time.Hour, 80.0)
	require.NotNil(t, sigLow)
	assert.True(t, sigLow.NonCompliant)
	assert.InDelta(t, 50.0, sigLow.Summary.ComplianceRatioPct, 0.01)
	assert.Contains(t, sigLow.SteeringCue, "50.0%")
	assert.Contains(t, sigLow.SteeringCue, "zqk grep --roi --since 24h")
}
