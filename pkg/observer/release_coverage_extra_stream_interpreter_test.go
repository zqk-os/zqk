package observer

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeObserverEvents(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func observerEventLine(t *testing.T, ev StreamEventRecord) string {
	t.Helper()
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReleaseCoverageExtraInterpretObserverStream(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	missing, err := InterpretStream(ctx, root, StreamInterpreterOptions{})
	if err != nil || missing.EventsScanned != 0 {
		t.Fatalf("missing stream result = %+v, err %v", missing, err)
	}
	if _, err := InterpretStream(ctx, " ", StreamInterpreterOptions{}); err == nil {
		t.Fatal("blank project root was accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := InterpretStream(cancelled, root, StreamInterpreterOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled interpretation error = %v", err)
	}

	events := StreamObserverEventsPath(root)
	writeObserverEvents(t, events,
		"",
		"{not json",
		observerEventLine(t, StreamEventRecord{Seq: 0, Command: "ignored"}),
		observerEventLine(t, StreamEventRecord{Seq: 1, Timestamp: "2026-12-20T00:00:00Z", StreamEventCommon: StreamEventCommon{CommandLine: "zqk object promote BLI-1"}}),
		observerEventLine(t, StreamEventRecord{Seq: 2, Command: "zqk object promote BLI-1", StreamEventCommon: StreamEventCommon{Hook: "pre"}}),
		observerEventLine(t, StreamEventRecord{Seq: 3, Command: "zqk system check", ExitCode: 124, ObjectID: "BLI-2"}),
		observerEventLine(t, StreamEventRecord{Seq: 4, Command: "zqk system check", Status: "timed_out"}),
		observerEventLine(t, StreamEventRecord{Seq: 5, Command: "zqk object promote BLI-3 --to done", Error: "lifecycle precondition failed"}),
		observerEventLine(t, StreamEventRecord{Seq: 6, Command: "zqk object update BLI-3", StreamEventCommon: StreamEventCommon{Reason: "invalid transition", Decision: "deny"}}),
		observerEventLine(t, StreamEventRecord{Seq: 7, Command: "zqk object list", ExitCode: 2, StreamEventCommon: StreamEventCommon{TargetPath: "objects"}}),
		observerEventLine(t, StreamEventRecord{Seq: 8, Command: "zqk object list", Status: "failed", StreamEventCommon: StreamEventCommon{Hook: "post_command"}}),
		observerEventLine(t, StreamEventRecord{Seq: 9, Command: "zqk object promote BLI-4 --to=done"}),
	)

	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	result, err := InterpretStream(ctx, root, StreamInterpreterOptions{
		MaxEventsPerRun: 50,
		Detectors:       append(DefaultStreamDetectors(), nil),
		Now:             func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatalf("interpret stream: %v", err)
	}
	if result.EventsScanned != 9 || result.Cursor.LastSeq != 9 {
		t.Fatalf("scanned %d events, last seq %d", result.EventsScanned, result.Cursor.LastSeq)
	}
	patterns := map[string]StreamRecommendation{}
	for _, rec := range result.Recommendations {
		patterns[rec.PatternID] = rec
	}
	for _, id := range []string{PatternBarePromoteLoop, PatternRepeatedTimeoutRetry, PatternLifecycleGuardBlindLoop, PatternRepeatedCommandFailure} {
		rec, ok := patterns[id]
		if !ok || rec.Occurrences < 2 || rec.RecommendedCommand == "" {
			t.Fatalf("recommendation for %s = %+v, found %v", id, rec, ok)
		}
	}
	if patterns[PatternBarePromoteLoop].TargetID != "BLI-1" {
		t.Fatalf("bare promote target = %q", patterns[PatternBarePromoteLoop].TargetID)
	}
	if len(LoadActiveStreamRecommendations(root)) != len(result.ActiveRecommendations) {
		t.Fatal("active recommendations differ from persisted active recommendations")
	}

	again, err := InterpretStream(ctx, root, StreamInterpreterOptions{})
	if err != nil || again.EventsScanned != 0 {
		t.Fatalf("second pass scanned %v events, err %v", again, err)
	}

	assertReleaseCoverageAcceptanceAndPromotion(t, ctx, root)
}

func assertReleaseCoverageAcceptanceAndPromotion(t *testing.T, ctx context.Context, root string) {
	t.Helper()
	accepted, promoted, err := MarkRecommendationAccepted(root, PatternBarePromoteLoop, 2)
	if err != nil || accepted == nil || !accepted.Accepted || promoted {
		t.Fatalf("first acceptance = %+v, promoted %v, err %v", accepted, promoted, err)
	}
	accepted, promoted, err = MarkRecommendationAccepted(root, " "+PatternBarePromoteLoop+" ", 2)
	if err != nil || !promoted || !accepted.PolicyCovered || accepted.PolicyID != "POL-STREAM-BARE_PROMOTE_LOOP" {
		t.Fatalf("second acceptance = %+v, promoted %v, err %v", accepted, promoted, err)
	}
	if _, _, err := MarkRecommendationAccepted(root, "missing_pattern", 0); err == nil {
		t.Fatal("accepting a missing recommendation succeeded")
	}
	if _, _, err := MarkRecommendationAccepted(root, "", 0); err == nil {
		t.Fatal("accepting a blank pattern succeeded")
	}
	if _, _, err := MarkRecommendationAccepted("", PatternBarePromoteLoop, 0); err == nil {
		t.Fatal("accepting with blank root succeeded")
	}
	if _, _, err := MarkRecommendationAccepted(t.TempDir(), PatternBarePromoteLoop, 0); err == nil {
		t.Fatal("accepting without persisted recommendations succeeded")
	}

	pol, err := PromotePatternToPolicy(root, PatternRepeatedTimeoutRetry, "", " repeated timeouts ")
	if err != nil || pol.PolicyID != "POL-STREAM-REPEATED_TIMEOUT_RETRY" || pol.Rationale != "repeated timeouts" {
		t.Fatalf("promoted policy = %+v, err %v", pol, err)
	}
	pol, err = PromotePatternToPolicy(t.TempDir(), "custom-pattern", "POL-CUSTOM", "manual")
	if err != nil || pol.PolicyID != "POL-CUSTOM" {
		t.Fatalf("explicit promotion = %+v, err %v", pol, err)
	}
	if _, err := PromotePatternToPolicy(root, "", "", ""); err == nil {
		t.Fatal("promotion without pattern succeeded")
	}
	if _, err := PromotePatternToPolicy("", PatternRepeatedTimeoutRetry, "", ""); err == nil {
		t.Fatal("promotion without root succeeded")
	}

	after, err := InterpretStream(ctx, root, StreamInterpreterOptions{})
	if err != nil {
		t.Fatalf("interpretation after promotion: %v", err)
	}
	if after.SuppressedDetectors < 2 {
		t.Fatalf("suppressed detectors = %d", after.SuppressedDetectors)
	}
	for _, rec := range LoadActiveStreamRecommendations(root) {
		if rec.PatternID == PatternBarePromoteLoop || rec.PatternID == PatternRepeatedTimeoutRetry {
			t.Fatalf("policy-covered recommendation remained active: %+v", rec)
		}
	}
}

func TestReleaseCoverageExtraStreamCursorAndIncrementalRead(t *testing.T) {
	root := t.TempDir()
	if _, err := LoadStreamInterpreterCursor("", ""); err == nil {
		t.Fatal("blank cursor root succeeded")
	}
	if state, err := LoadStreamRecommendationsState(""); err != nil || state != nil {
		t.Fatalf("blank recommendations root = %+v, err %v", state, err)
	}
	if LoadActiveStreamRecommendations("") != nil {
		t.Fatal("blank root returned active recommendations")
	}

	stateDir := filepath.Dir(StreamInterpreterCursorPath(root))
	if err := fileutil.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(StreamInterpreterCursorPath(root), []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cursor, err := LoadStreamInterpreterCursor(root, "consumer")
	if err != nil || cursor.ConsumerID != "consumer" {
		t.Fatalf("empty cursor = %+v, err %v", cursor, err)
	}
	if err := fileutil.WriteFile(StreamInterpreterCursorPath(root), []byte(`{"last_seq":4}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cursor, err = LoadStreamInterpreterCursor(root, "")
	if err != nil || cursor.Schema != StreamInterpreterCursorSchema || cursor.ConsumerID != defaultStreamConsumerID || cursor.PatternStats == nil || cursor.PromotedPolicies == nil {
		t.Fatalf("defaulted cursor = %+v, err %v", cursor, err)
	}
	if err := fileutil.WriteFile(StreamInterpreterCursorPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStreamInterpreterCursor(root, ""); err == nil {
		t.Fatal("corrupt cursor loaded")
	}

	if err := fileutil.WriteFile(StreamRecommendationsPath(root), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, err := LoadStreamRecommendationsState(root); err != nil || state != nil {
		t.Fatalf("empty recommendations = %+v, err %v", state, err)
	}
	if err := fileutil.WriteFile(StreamRecommendationsPath(root), []byte(`{"recommendations":[{"pattern_id":"p","evidence_seqs":[1,3]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := LoadStreamRecommendationsState(root)
	if err != nil || state.Schema != StreamRecommendationsSchema || state.PromotedPolicies == nil {
		t.Fatalf("recommendations = %+v, err %v", state, err)
	}
	if state.Recommendations[0].EvidenceSeqsLast() != 3 || (StreamRecommendation{}).EvidenceSeqsLast() != 0 {
		t.Fatal("evidence sequence lookup returned the wrong sequence")
	}
	if err := fileutil.WriteFile(StreamRecommendationsPath(root), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStreamRecommendationsState(root); err == nil {
		t.Fatal("corrupt recommendations loaded")
	}
	if LoadActiveStreamRecommendations(root) != nil {
		t.Fatal("corrupt recommendations returned active entries")
	}

	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(StreamInterpreterCursorPath(dirRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStreamInterpreterCursor(dirRoot, ""); err == nil {
		t.Fatal("directory cursor was loaded")
	}
	if err := fileutil.MkdirAll(StreamRecommendationsPath(dirRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStreamRecommendationsState(dirRoot); err == nil {
		t.Fatal("directory recommendations file was loaded")
	}
	eventDir := filepath.Join(dirRoot, "events.jsonl")
	if err := fileutil.MkdirAll(eventDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InterpretStream(context.Background(), dirRoot, StreamInterpreterOptions{EventsPath: eventDir}); err == nil {
		t.Fatal("directory event stream was interpreted")
	}

	assertReleaseCoverageIncrementalReads(t)
}

func assertReleaseCoverageIncrementalReads(t *testing.T) {
	t.Helper()
	events := filepath.Join(t.TempDir(), "events.jsonl")
	first := observerEventLine(t, StreamEventRecord{Seq: 1, Command: "one"})
	second := observerEventLine(t, StreamEventRecord{Seq: 2, Command: "two"})
	third := observerEventLine(t, StreamEventRecord{Seq: 3, Command: "three"})
	content := first + "\n" + second + "\n" + third + "\n" + `{"seq":4`
	if err := fileutil.WriteFile(events, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	offset := int64(len(first) + 1)
	read, err := readIncrementalStreamEvents(context.Background(), events, int64(len(content)), 1, offset, 1)
	if err != nil {
		t.Fatalf("incremental read: %v", err)
	}
	if len(read.Events) != 1 || read.Events[0].Seq != 2 || !read.BudgetCapped {
		t.Fatalf("budgeted incremental read = %+v", read)
	}
	stale, err := readIncrementalStreamEvents(context.Background(), events, int64(len(content)), 1, offset+2, 10)
	if err != nil {
		t.Fatalf("stale offset read: %v", err)
	}
	if stale.SkippedBySeq != 1 || len(stale.Events) != 2 {
		t.Fatalf("stale offset read = %+v", stale)
	}
	mismatched, err := readIncrementalStreamEvents(context.Background(), events, int64(len(content)), 9, offset, 10)
	if err != nil || mismatched.SkippedBySeq < 1 {
		t.Fatalf("mismatched cursor read = %+v, err %v", mismatched, err)
	}
	if _, err := readIncrementalStreamEvents(context.Background(), filepath.Join(t.TempDir(), "missing.jsonl"), 0, 0, 0, 10); err == nil {
		t.Fatal("missing event stream was read")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readIncrementalStreamEvents(cancelled, events, int64(len(content)), 0, 0, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read error = %v", err)
	}

	oversized := filepath.Join(t.TempDir(), "oversized.jsonl")
	huge := strings.Repeat("x", maxStreamEventLineBytes+10)
	if err := fileutil.WriteFile(oversized, []byte(huge+"\n"+observerEventLine(t, StreamEventRecord{Seq: 5})+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := fileutil.Stat(oversized)
	if err != nil {
		t.Fatal(err)
	}
	read, err = readIncrementalStreamEvents(context.Background(), oversized, info.Size(), 0, 0, 10)
	if err != nil || len(read.Events) != 1 || read.Events[0].Seq != 5 {
		t.Fatalf("oversized line read = %+v, err %v", read, err)
	}
}

func TestReleaseCoverageExtraStreamHelperBehavior(t *testing.T) {
	normalized := normalizeStreamEventRecord(StreamEventRecord{StreamEventCommon: StreamEventCommon{Hook: "post", CommandLine: "zqk object list", TargetPath: "path", Reason: "denied", Decision: "deny"}})
	if normalized.HookPhase != "post" || normalized.Command != "zqk object list" || normalized.Args != "path" || normalized.Error != "denied" {
		t.Fatalf("normalized event = %+v", normalized)
	}
	allowed := normalizeStreamEventRecord(StreamEventRecord{StreamEventCommon: StreamEventCommon{Reason: "ok", Decision: "allow"}})
	if allowed.Error != "" {
		t.Fatalf("allowed decision copied reason into error: %q", allowed.Error)
	}
	if formatEvidenceSeqPreview(nil) != "none" || formatEvidenceSeqPreview([]int64{1, 2, 3, 4, 5, 6, 7}) != "3,4,5,6,7" {
		t.Fatal("evidence preview formatting is wrong")
	}
	if defaultPromotedPolicyID(" ") != "POL-STREAM-STREAM_PATTERN" || defaultPromotedPolicyID("a-b c") != "POL-STREAM-A_B_C" {
		t.Fatal("default promoted policy id is wrong")
	}
	if got := appendCappedSeq([]int64{1, 2}, 2, 2); len(got) != 2 {
		t.Fatalf("duplicate sequence appended: %v", got)
	}
	if got := appendCappedSeq([]int64{1, 2}, 3, 2); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("capped sequences = %v", got)
	}
	if clonePatternCounter(nil).Occurrences != 0 {
		t.Fatal("nil counter clone was not empty")
	}
	if clonePromotedPolicies(nil) != nil || cloneRecommendations(nil) != nil {
		t.Fatal("empty clones were not nil")
	}
	if len(flattenSortedRecommendations(nil, nil)) != 0 {
		t.Fatal("empty recommendations were not empty")
	}
	flat := flattenSortedRecommendations(map[string]StreamRecommendation{
		"b": {PatternID: "b"},
		"a": {PatternID: "a"},
	}, map[string]PromotedPolicy{"b": {PolicyID: "POL-B"}})
	if flat[0].PatternID != "a" || !flat[1].PolicyCovered || flat[1].PolicyID != "POL-B" {
		t.Fatalf("flattened recommendations = %+v", flat)
	}
	if !hasExplicitToFlag("object promote bli --to") || hasExplicitToFlag("object promote bli") {
		t.Fatal("explicit --to detection is wrong")
	}
	if extractTargetObjectID(StreamEventRecord{Command: "promote REQ-12"}) != "REQ-12" || extractTargetObjectID(StreamEventRecord{}) != "" {
		t.Fatal("target object extraction is wrong")
	}
}
