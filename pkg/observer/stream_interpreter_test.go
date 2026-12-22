package observer

import (
	"context"
	"encoding/json"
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

func appendStreamEventsJSONL(t *testing.T, projectRoot string, events ...StreamEventRecord) {
	t.Helper()
	eventsPath := StreamObserverEventsPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))
	var b strings.Builder
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		require.NoError(t, err)
		b.Write(raw)
		b.WriteByte('\n')
	}
	f, err := fileutil.OpenFile(eventsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, paths.FilePerm600)
	require.NoError(t, err)
	defer func() {
		_ = f.Close()
	}()
	_, err = f.WriteString(b.String())
	require.NoError(t, err)
}

type spyDetector struct {
	id    string
	seen  []int64
	calls int
}

func (s *spyDetector) PatternID() string { return s.id }

func (s *spyDetector) Detect(ev StreamEventRecord, _ *PatternCounter) *DetectorMatch {
	s.calls++
	s.seen = append(s.seen, ev.Seq)
	return nil
}

func TestStreamInterpreter_MissingStreamAndBoundaryGuards(t *testing.T) {
	t.Parallel()

	// Blank project root fails closed.
	_, err := InterpretStream(context.Background(), "   ", StreamInterpreterOptions{})
	require.Error(t, err)

	// Canceled context fails closed.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = InterpretStream(canceled, t.TempDir(), StreamInterpreterOptions{})
	require.ErrorIs(t, err, context.Canceled)

	// Missing events.jsonl returns clean empty result.
	root := t.TempDir()
	res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 0, res.EventsScanned)
	assert.Equal(t, int64(0), res.Cursor.LastSeq)
	assert.Empty(t, res.Recommendations)
	assert.Empty(t, res.ActiveRecommendations)
	assert.Nil(t, LoadActiveStreamRecommendations(root))
	assert.Nil(t, LoadActiveStreamRecommendations(""))

	// Symlink stream file is refused fail-closed.
	symRoot := t.TempDir()
	target := filepath.Join(symRoot, "real.jsonl")
	require.NoError(t, fileutil.WriteFile(target, []byte(`{"seq":1}`+"\n"), paths.FilePerm600))
	eventsPath := StreamObserverEventsPath(symRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))
	require.NoError(t, os.Symlink(target, eventsPath))
	_, err = InterpretStream(context.Background(), symRoot, StreamInterpreterOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-regular")
}

func TestStreamInterpreter_IncrementalCursorAndMaxEventsBudget(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for i := int64(1); i <= 7; i++ {
		appendStreamEventsJSONL(t, root, StreamEventRecord{
			Seq:       i,
			Timestamp: "2026-12-17T00:00:00Z",
			Command:   "zqk object get BLI-1",
			ExitCode:  0,
			Status:    "ok",
		})
	}

	spy := &spyDetector{id: "spy_pattern"}
	// Run 1: capped at 3 events.
	res1, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 3,
		Detectors:       []StreamDetector{spy},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res1.EventsScanned)
	assert.True(t, res1.BudgetCapped)
	assert.Equal(t, int64(3), res1.Cursor.LastSeq)
	assert.Equal(t, []int64{1, 2, 3}, spy.seen)

	// Run 2: picks up at seq 4..6 without re-scanning 1..3.
	spy.seen = nil
	res2, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 3,
		Detectors:       []StreamDetector{spy},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res2.EventsScanned)
	assert.True(t, res2.BudgetCapped)
	assert.Equal(t, int64(6), res2.Cursor.LastSeq)
	assert.Equal(t, []int64{4, 5, 6}, spy.seen)

	// Run 3: processes final seq 7.
	spy.seen = nil
	res3, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 3,
		Detectors:       []StreamDetector{spy},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res3.EventsScanned)
	assert.False(t, res3.BudgetCapped)
	assert.Equal(t, int64(7), res3.Cursor.LastSeq)
	assert.Equal(t, []int64{7}, spy.seen)

	// Run 4: no new events -> 0 scanned.
	spy.seen = nil
	res4, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 3,
		Detectors:       []StreamDetector{spy},
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res4.EventsScanned)
	assert.Empty(t, spy.seen)

	// Simulated compaction: rewrite stream with seq 6..8 (file shrinks below LastOffset).
	eventsPath := StreamObserverEventsPath(root)
	var compacted strings.Builder
	for _, ev := range []StreamEventRecord{
		{Seq: 6, Command: "zqk object get BLI-1"},
		{Seq: 7, Command: "zqk object get BLI-1"},
		{Seq: 8, Command: "zqk object get BLI-1"},
	} {
		raw, merr := json.Marshal(ev)
		require.NoError(t, merr)
		compacted.Write(raw)
		compacted.WriteByte('\n')
	}
	require.NoError(t, fileutil.WriteFile(eventsPath, []byte(compacted.String()), paths.FilePerm600))

	spy.seen = nil
	res5, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		MaxEventsPerRun: 10,
		Detectors:       []StreamDetector{spy},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, res5.EventsSkippedBySeq, "seqs 6 and 7 must be skipped by monotonic LastSeq")
	assert.Equal(t, 1, res5.EventsScanned)
	assert.Equal(t, int64(8), res5.Cursor.LastSeq)
	assert.Equal(t, []int64{8}, spy.seen)
}

func TestStreamInterpreter_DetectsAllFourStrugglePatternsAndWrites0600(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	fixedNow := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)

	appendStreamEventsJSONL(t, root,
		// Explicit --to promote should NOT trigger bare_promote_loop.
		StreamEventRecord{Seq: 1, Command: "zqk object promote BLI-10 --to active", ExitCode: 0},
		// Bare promote loop (seqs 2, 3).
		StreamEventRecord{Seq: 2, Command: "zqk object promote BLI-42", ExitCode: 0},
		StreamEventRecord{Seq: 3, Command: "zqk object promote BLI-42", ExitCode: 0},
		// Repeated timeout retry (seqs 4, 5).
		StreamEventRecord{Seq: 4, Command: "zqk test run TST-1", ExitCode: 124, Error: "command timed out after 30s"},
		StreamEventRecord{Seq: 5, Command: "zqk test run TST-1", Status: "timeout", Error: "context deadline exceeded"},
		// Lifecycle guard blind retry (seqs 6, 7).
		StreamEventRecord{Seq: 6, Command: "zqk object promote BLI-99 --to completed", ExitCode: 1, Error: "lifecycle guard: missing required field criteria_refs"},
		StreamEventRecord{Seq: 7, Command: "zqk object promote BLI-99 --to completed", ExitCode: 1, Error: "cannot promote: precondition failed"},
		// Repeated general command failure (seqs 8, 9).
		StreamEventRecord{Seq: 8, Command: "zqk object update BLI-77 --field status=bogus", ExitCode: 1, Status: "error", Error: "unknown status"},
		StreamEventRecord{Seq: 9, Command: "zqk object update BLI-77 --field status=bogus", ExitCode: 1, Status: "failed", Error: "validation rejected"},
	)

	res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{
		Now: func() time.Time { return fixedNow },
	})
	require.NoError(t, err)
	assert.Equal(t, 9, res.EventsScanned)
	assert.Equal(t, 4, res.ActiveDetectors)
	assert.Equal(t, 0, res.SuppressedDetectors)
	require.Len(t, res.ActiveRecommendations, 4)

	byID := map[string]StreamRecommendation{}
	for _, r := range res.ActiveRecommendations {
		byID[r.PatternID] = r
	}

	bare := byID[PatternBarePromoteLoop]
	assert.Equal(t, 2, bare.Occurrences)
	assert.Equal(t, []int64{2, 3}, bare.EvidenceSeqs)
	assert.Contains(t, bare.RecommendedCommand, "object promote BLI-42 --to <status>")
	assert.Contains(t, bare.Why, "object requirements BLI-42")
	assert.False(t, bare.Accepted)
	assert.False(t, bare.PolicyCovered)

	timeoutRec := byID[PatternRepeatedTimeoutRetry]
	assert.Equal(t, 2, timeoutRec.Occurrences)
	assert.Equal(t, []int64{4, 5}, timeoutRec.EvidenceSeqs)
	assert.Contains(t, timeoutRec.RecommendedCommand, "config/command_timeouts.yaml")
	assert.Contains(t, timeoutRec.RecommendedCommand, "--timeout")

	guardRec := byID[PatternLifecycleGuardBlindLoop]
	assert.Equal(t, 2, guardRec.Occurrences)
	assert.Equal(t, []int64{6, 7}, guardRec.EvidenceSeqs)
	assert.Contains(t, guardRec.RecommendedCommand, "object requirements BLI-99")

	failRec := byID[PatternRepeatedCommandFailure]
	assert.Equal(t, 2, failRec.Occurrences)
	assert.Equal(t, []int64{8, 9}, failRec.EvidenceSeqs)
	assert.Contains(t, failRec.RecommendedCommand, "--dry-run")

	// Verify 0600 permissions on persisted state files.
	for _, path := range []string{StreamInterpreterCursorPath(root), StreamRecommendationsPath(root)} {
		info, statErr := os.Stat(path)
		require.NoError(t, statErr)
		assert.Equal(t, paths.FilePerm600, info.Mode().Perm(), "expected 0600 permissions on %s", path)
	}
}

func TestStreamInterpreter_AcceptanceAndPolicyPromotionSuppressesFutureWorkload(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	appendStreamEventsJSONL(t, root,
		StreamEventRecord{Seq: 1, Command: "zqk object promote BLI-5", ExitCode: 0},
		StreamEventRecord{Seq: 2, Command: "zqk object promote BLI-5", ExitCode: 0},
		StreamEventRecord{Seq: 3, Command: "zqk test run TST-2", ExitCode: 124, Error: "timeout"},
		StreamEventRecord{Seq: 4, Command: "zqk test run TST-2", ExitCode: 124, Error: "timeout"},
	)

	res1, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	assert.Equal(t, 4, res1.ActiveDetectors)
	assert.Equal(t, 0, res1.SuppressedDetectors)
	assert.Len(t, res1.ActiveRecommendations, 2)

	// Accept bare_promote_loop once (below threshold 2 -> accepted=true, policy_covered=false).
	rec1, promoted, err := MarkRecommendationAccepted(root, PatternBarePromoteLoop, 2)
	require.NoError(t, err)
	assert.True(t, rec1.Accepted)
	assert.Equal(t, 1, rec1.AcceptedCount)
	assert.False(t, promoted)
	assert.False(t, rec1.PolicyCovered)

	// Accept a second time -> crosses threshold 2 -> auto-promotes to policy coverage!
	rec2, promoted, err := MarkRecommendationAccepted(root, PatternBarePromoteLoop, 2)
	require.NoError(t, err)
	assert.True(t, promoted)
	assert.True(t, rec2.PolicyCovered)
	assert.Equal(t, "POL-STREAM-BARE_PROMOTE_LOOP", rec2.PolicyID)

	// Also explicitly promote repeated_timeout_retry.
	pol, err := PromotePatternToPolicy(root, PatternRepeatedTimeoutRetry, "POL-TIMEOUT-BUDGET-001", "Enforced in pre-command guard")
	require.NoError(t, err)
	assert.Equal(t, "POL-TIMEOUT-BUDGET-001", pol.PolicyID)

	// Active recommendations should now be empty (all covered by promoted policies).
	assert.Empty(t, LoadActiveStreamRecommendations(root))

	// Append more bare_promote_loop and timeout events; interpreter suppresses both detectors
	// so ActiveDetectors drops from 4 -> 2 and DetectorChecksExecuted per event drops by 50%!
	appendStreamEventsJSONL(t, root,
		StreamEventRecord{Seq: 5, Command: "zqk object promote BLI-5", ExitCode: 0},
		StreamEventRecord{Seq: 6, Command: "zqk test run TST-2", ExitCode: 124, Error: "timeout"},
	)

	res2, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, res2.EventsScanned)
	assert.Equal(t, 2, res2.ActiveDetectors)
	assert.Equal(t, 2, res2.SuppressedDetectors)
	assert.Equal(t, 4, res2.DetectorChecksExecuted, "2 events * 2 remaining active detectors")
	assert.Empty(t, res2.ActiveRecommendations)
	assert.Len(t, res2.PromotedPolicies, 2)

	// Negative acceptance / promotion error checks.
	_, _, err = MarkRecommendationAccepted(root, "nonexistent_pattern", 2)
	require.Error(t, err)
	_, err = PromotePatternToPolicy("", PatternBarePromoteLoop, "", "")
	require.Error(t, err)
	_, err = PromotePatternToPolicy(root, "  ", "", "")
	require.Error(t, err)
}

func TestStreamInterpreter_MalformedAndTrailingPartialLinesAndSecretSafety(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	eventsPath := StreamObserverEventsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))

	// Include malformed JSON, a secret-bearing args string, and an incomplete trailing line without newline.
	syntheticToken := "ghp_" + strings.Repeat("a", 36)
	content := strings.Join([]string{
		`{not-valid-json`,
		`{"seq":1,"command":"zqk object promote BLI-1","args":"--token ` + syntheticToken + `"}`,
		`{"seq":2,"command":"zqk object promote BLI-1","args":"--token ` + syntheticToken + `"}`,
		`{"seq":3,"command":"partial`,
	}, "\n")
	require.NoError(t, fileutil.WriteFile(eventsPath, []byte(content), paths.FilePerm600))

	res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, res.EventsScanned)
	assert.Equal(t, int64(2), res.Cursor.LastSeq)
	require.Len(t, res.ActiveRecommendations, 1)
	assert.NotContains(t, res.ActiveRecommendations[0].Why, "ghp_")
	assert.NotContains(t, res.ActiveRecommendations[0].RecommendedCommand, "ghp_")

	// Finish writing seq 3 and verify it is picked up on the next run!
	f, err := fileutil.OpenFile(eventsPath, os.O_WRONLY|os.O_APPEND, paths.FilePerm600)
	require.NoError(t, err)
	_, err = f.WriteString(`_completed"}` + "\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	res2, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res2.EventsScanned)
	assert.Equal(t, int64(3), res2.Cursor.LastSeq)
}

func TestStreamTee_To_StreamInterpreter_EndToEnd(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	tee := NewStreamTee(StreamTeeConfig{
		ProjectRoot: root,
		Enabled:     true,
		BufferSize:  16,
	})
	require.True(t, tee.Tee(StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "antigravity",
			ToolName:    "run_command",
			Decision:    "allow",
			CommandLine: "zqk object promote BLI-77",
		},
	}))
	require.True(t, tee.Tee(StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "antigravity",
			ToolName:    "run_command",
			Decision:    "allow",
			CommandLine: "zqk object promote BLI-77",
		},
	}))
	require.True(t, tee.Tee(StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "antigravity",
			ToolName:    "run_command",
			Decision:    "deny",
			Reason:      "lifecycle precondition guard blocked BLI-77",
			CommandLine: "zqk object get BLI-77",
		},
	}))
	require.True(t, tee.Tee(StreamEvent{
		StreamEventCommon: StreamEventCommon{
			Hook:        StreamHookPreCommand,
			Vendor:      "antigravity",
			ToolName:    "run_command",
			Decision:    "deny",
			Reason:      "lifecycle precondition guard blocked BLI-77",
			CommandLine: "zqk object get BLI-77",
		},
	}))
	flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, tee.Flush(flushCtx))
	require.NoError(t, tee.Close())

	res, err := InterpretStream(context.Background(), root, StreamInterpreterOptions{})
	require.NoError(t, err)
	assert.Equal(t, 4, res.EventsScanned)
	assert.Len(t, res.ActiveRecommendations, 2)
}
