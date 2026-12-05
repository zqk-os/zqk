package interceptor

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"gopkg.in/yaml.v3"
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

func TestSummarizeCompliance_PerToolBreakdownAndNormalization(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	events := []ComplianceEvent{
		{Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true, CommandLine: `zgrep "A" pkg/`, EstimatedTokensSaved: 6000},
		{Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true, CommandLine: `zgrep "B" pkg/`, EstimatedTokensSaved: 6000},
		{Kind: ComplianceKindZgrep, Tool: "zqk grep", Compliant: true, CommandLine: `zqk grep "C" pkg/`, EstimatedTokensSaved: 6000},
		{Kind: ComplianceKindZgrep, Tool: "   ", Compliant: true, CommandLine: `zgrep "D" pkg/`, EstimatedTokensSaved: 6000},
		{Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep -rn "A" pkg/`},
		{Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep -rn "B" pkg/`},
		{Kind: ComplianceKindRawSearchIntercepted, Tool: "rg", Compliant: false, CommandLine: `rg "C" pkg/`},
		{Kind: ComplianceKindRawFindNudge, Tool: "find", Compliant: false, CommandLine: `find pkg/ -name "*.go"`},
		{Kind: ComplianceKindRawSearchIntercepted, Tool: "", Compliant: false, CommandLine: `grep "D" pkg/`},
	}
	for _, ev := range events {
		require.NoError(t, RecordComplianceEvent(root, ev))
	}

	summary, err := SummarizeCompliance(root)
	require.NoError(t, err)
	assert.Equal(t, 9, summary.TotalSearchInvocations)
	assert.Equal(t, 4, summary.ZgrepCompliantCount)
	assert.Equal(t, 5, summary.RawSearchNonCompliantCount)
	assert.Equal(t, map[string]int{
		"zgrep":    2,
		"zqk grep": 1,
		"unknown":  1,
	}, summary.CompliantByTool)
	assert.Equal(t, map[string]int{
		"grep":    2,
		"rg":      1,
		"find":    1,
		"unknown": 1,
	}, summary.InterceptedByTool)
	assert.Equal(t, []InterceptedToolStat{
		{Tool: "grep", Count: 2},
		{Tool: "find", Count: 1},
		{Tool: "rg", Count: 1},
		{Tool: "unknown", Count: 1},
	}, summary.TopIntercepted)
}

func TestSummarizeCompliance_DeterministicSortTieBreaking(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Insert tied counts in reverse alphabetical order to verify deterministic tie-breaking.
	tools := []string{"rg", "grep", "git-grep", "find", "rg", "find", "ag", "ag", "ag"}
	for _, tool := range tools {
		require.NoError(t, RecordComplianceEvent(root, ComplianceEvent{
			Kind:        ComplianceKindRawSearchIntercepted,
			Tool:        tool,
			Compliant:   false,
			CommandLine: tool + ` "needle" pkg/`,
		}))
	}

	summary, err := SummarizeCompliance(root)
	require.NoError(t, err)
	assert.Nil(t, summary.CompliantByTool)
	assert.Equal(t, []InterceptedToolStat{
		{Tool: "ag", Count: 3},
		{Tool: "find", Count: 2},
		{Tool: "rg", Count: 2},
		{Tool: "git-grep", Count: 1},
		{Tool: "grep", Count: 1},
	}, summary.TopIntercepted)
}

func TestSummarizeComplianceSince_WindowFiltering(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	now := time.Now().UTC().Truncate(time.Second)
	oldTS := now.Add(-48 * time.Hour).Format(time.RFC3339)
	recentTS := now.Add(-2 * time.Hour).Format(time.RFC3339)
	boundaryTS := now.Add(-24 * time.Hour).Format(time.RFC3339)

	events := []ComplianceEvent{
		// Excluded (before window)
		{Timestamp: oldTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "rg", Compliant: false, CommandLine: `rg "old" pkg/`},
		{Timestamp: oldTS, Kind: ComplianceKindZgrep, Tool: "zqk grep", Compliant: true, CommandLine: `zqk grep "old" pkg/`, EstimatedTokensSaved: 6000},
		// Included (at boundary)
		{Timestamp: boundaryTS, Kind: ComplianceKindRawFindNudge, Tool: "find", Compliant: false, CommandLine: `find pkg/ -name "*.go"`},
		// Included (inside window)
		{Timestamp: recentTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep -rn "new" pkg/`},
		{Timestamp: recentTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep -rn "new2" pkg/`},
		{Timestamp: recentTS, Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true, CommandLine: `zgrep "new" pkg/`, EstimatedTokensSaved: 6000},
	}
	for _, ev := range events {
		require.NoError(t, RecordComplianceEvent(root, ev))
	}

	since := now.Add(-24 * time.Hour)
	summary, err := SummarizeComplianceSince(root, since)
	require.NoError(t, err)
	assert.Equal(t, 4, summary.TotalSearchInvocations)
	assert.Equal(t, 1, summary.ZgrepCompliantCount)
	assert.Equal(t, 3, summary.RawSearchNonCompliantCount)
	assert.Equal(t, map[string]int{"zgrep": 1}, summary.CompliantByTool)
	assert.Equal(t, map[string]int{"grep": 2, "find": 1}, summary.InterceptedByTool)
	assert.Equal(t, []InterceptedToolStat{
		{Tool: "grep", Count: 2},
		{Tool: "find", Count: 1},
	}, summary.TopIntercepted)

	// Window in the future excludes all events and leaves breakdown maps/slices nil.
	futureSummary, err := SummarizeComplianceSince(root, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 0, futureSummary.TotalSearchInvocations)
	assert.Nil(t, futureSummary.CompliantByTool)
	assert.Nil(t, futureSummary.InterceptedByTool)
	assert.Nil(t, futureSummary.TopIntercepted)
}

func TestSummarizeComplianceMultiSince_MergesPerToolBreakdown(t *testing.T) {
	t.Parallel()
	rootA := t.TempDir()
	rootB := t.TempDir()
	rootEmpty := t.TempDir()

	now := time.Now().UTC().Truncate(time.Second)
	oldTS := now.Add(-72 * time.Hour).Format(time.RFC3339)
	recentTS := now.Add(-1 * time.Hour).Format(time.RFC3339)

	require.NoError(t, RecordComplianceEvent(rootA, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true, CommandLine: `zgrep "A" pkg/`, EstimatedTokensSaved: 6000,
	}))
	require.NoError(t, RecordComplianceEvent(rootA, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep "A" pkg/`,
	}))
	require.NoError(t, RecordComplianceEvent(rootA, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindRawFindNudge, Tool: "find", Compliant: false, CommandLine: `find pkg/`,
	}))
	require.NoError(t, RecordComplianceEvent(rootA, ComplianceEvent{
		Timestamp: oldTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "rg", Compliant: false, CommandLine: `rg "old" pkg/`,
	}))

	require.NoError(t, RecordComplianceEvent(rootB, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true, CommandLine: `zgrep "B" pkg/`, EstimatedTokensSaved: 6000,
	}))
	require.NoError(t, RecordComplianceEvent(rootB, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindZgrep, Tool: "zqk grep", Compliant: true, CommandLine: `zqk grep "B" pkg/`, EstimatedTokensSaved: 6000,
	}))
	require.NoError(t, RecordComplianceEvent(rootB, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindRawFindNudge, Tool: "find", Compliant: false, CommandLine: `find cmd/`,
	}))
	require.NoError(t, RecordComplianceEvent(rootB, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false, CommandLine: `grep "B" cmd/`,
	}))
	require.NoError(t, RecordComplianceEvent(rootB, ComplianceEvent{
		Timestamp: recentTS, Kind: ComplianceKindRawSearchIntercepted, Tool: "", Compliant: false, CommandLine: `grep "C" cmd/`,
	}))

	summary, err := SummarizeComplianceMultiSince([]string{"", rootA, rootB, rootEmpty}, now.Add(-24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 8, summary.TotalSearchInvocations)
	assert.Equal(t, 3, summary.ZgrepCompliantCount)
	assert.Equal(t, 5, summary.RawSearchNonCompliantCount)
	assert.Equal(t, 18000, summary.EstimatedTokensSaved)
	assert.InDelta(t, 37.5, summary.ComplianceRatioPct, 0.01)
	assert.Equal(t, map[string]int{
		"zgrep":    2,
		"zqk grep": 1,
	}, summary.CompliantByTool)
	assert.Equal(t, map[string]int{
		"find":    2,
		"grep":    2,
		"unknown": 1,
	}, summary.InterceptedByTool)
	assert.Equal(t, []InterceptedToolStat{
		{Tool: "find", Count: 2},
		{Tool: "grep", Count: 2},
		{Tool: "unknown", Count: 1},
	}, summary.TopIntercepted)
}

func TestSummarizeCompliance_EmptyLogOmission(t *testing.T) {
	t.Parallel()
	emptyRoot := t.TempDir()

	summary, err := SummarizeCompliance(emptyRoot)
	require.NoError(t, err)
	assert.Equal(t, 0, summary.TotalSearchInvocations)
	assert.Nil(t, summary.InterceptedByTool)
	assert.Nil(t, summary.CompliantByTool)
	assert.Nil(t, summary.TopIntercepted)

	jsonBytes, err := json.Marshal(summary)
	require.NoError(t, err)
	jsonStr := string(jsonBytes)
	assert.NotContains(t, jsonStr, "intercepted_by_tool")
	assert.NotContains(t, jsonStr, "compliant_by_tool")
	assert.NotContains(t, jsonStr, "top_intercepted")

	yamlBytes, err := yaml.Marshal(summary)
	require.NoError(t, err)
	yamlStr := string(yamlBytes)
	assert.NotContains(t, yamlStr, "intercepted_by_tool")
	assert.NotContains(t, yamlStr, "compliant_by_tool")
	assert.NotContains(t, yamlStr, "top_intercepted")

	multiEmpty, err := SummarizeComplianceMulti([]string{emptyRoot, ""})
	require.NoError(t, err)
	assert.Nil(t, multiEmpty.InterceptedByTool)
	assert.Nil(t, multiEmpty.CompliantByTool)
	assert.Nil(t, multiEmpty.TopIntercepted)
}
