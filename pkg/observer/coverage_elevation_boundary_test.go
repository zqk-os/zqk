package observer

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type panicExtractor struct{}

func (panicExtractor) Language() string   { return "go" }
func (panicExtractor) FileSuffix() string { return ".go" }
func (panicExtractor) ExtractFile(_ context.Context, _ string, _ []byte) ([]Entity, error) {
	panic("boom extractor")
}

type failingExtractor struct{ err error }

func (f failingExtractor) Language() string   { return "go" }
func (f failingExtractor) FileSuffix() string { return ".go" }
func (f failingExtractor) ExtractFile(_ context.Context, _ string, _ []byte) ([]Entity, error) {
	return nil, f.err
}

type failingOpenFS struct {
	inner    fs.FS
	failName string
}

func (f failingOpenFS) Open(name string) (fs.File, error) {
	if name == f.failName {
		return nil, errors.New("synthetic open failure")
	}
	return f.inner.Open(name)
}

type customStreamDetector struct {
	id    string
	match *DetectorMatch
}

func (d customStreamDetector) PatternID() string { return d.id }
func (d customStreamDetector) Detect(_ StreamEventRecord, _ *PatternCounter) *DetectorMatch {
	return d.match
}

type boundaryBatchConn struct {
	mockGraphConn
	panicBatch  bool
	blockCh     chan struct{}
	enteredCh   chan struct{}
	enteredOnce sync.Once
}

func (b *boundaryBatchConn) ExecuteBatch(ctx context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
	if b.panicBatch {
		panic("batch panic")
	}
	if b.enteredCh != nil {
		b.enteredOnce.Do(func() { close(b.enteredCh) })
	}
	if b.blockCh != nil {
		select {
		case <-b.blockCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &provider.BatchResult{}, nil
}

type stubStorageProvider struct {
	storage.ObjectStorageProvider
}

func mustWriteFile(t *testing.T, target string, content []byte) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(target), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(target), err)
	}
	if err := fileutil.WriteFile(target, content, paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
}

func TestStreamTee_NilDisabledClosedAndFlushCancellationBoundaries(t *testing.T) {
	var nilTee *StreamTee
	if nilTee.IsEnabled() {
		t.Fatal("nil StreamTee must not be enabled")
	}
	if nilTee.DroppedOldest() != 0 {
		t.Fatalf("expected 0 dropped from nil tee, got %d", nilTee.DroppedOldest())
	}
	if snap := nilTee.Snapshot(); snap.Enabled || snap.Buffered != 0 {
		t.Fatalf("expected empty snapshot from nil tee, got %+v", snap)
	}
	if err := nilTee.Flush(context.Background()); err != nil {
		t.Fatalf("expected nil from nil tee Flush, got %v", err)
	}
	if err := nilTee.Close(); err != nil {
		t.Fatalf("expected nil from nil tee Close, got %v", err)
	}

	disabled := NewStreamTee(StreamTeeConfig{Enabled: false})
	if disabled.IsEnabled() {
		t.Fatal("disabled tee must report IsEnabled() == false")
	}
	if err := disabled.Flush(context.Background()); err != nil {
		t.Fatalf("disabled Flush error: %v", err)
	}
	if err := disabled.Close(); err != nil {
		t.Fatalf("disabled Close error: %v", err)
	}

	// Enabled tee: Flush(nil) before start, then start, close twice, Tee/Flush after close.
	eventsPath := filepath.Join(t.TempDir(), "events.jsonl")
	tee := NewStreamTee(StreamTeeConfig{EventsPath: eventsPath, Enabled: true})
	if !tee.IsEnabled() {
		t.Fatal("enabled tee must report IsEnabled() == true")
	}
	if err := tee.Flush(nil); err != nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatalf("Flush(nil) before start failed: %v", err)
	}
	if !tee.Tee(StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "pre_tool"}}) {
		t.Fatal("expected first Tee to succeed")
	}
	if err := tee.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := tee.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if tee.Tee(StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "after_close"}}) {
		t.Fatal("expected Tee after Close to return false")
	}
	if err := tee.Flush(context.Background()); err != nil {
		t.Fatalf("Flush after Close failed: %v", err)
	}

	// Exercise Flush context cancellation and shutdown flush draining via beforeWriteHook.
	hookPath := filepath.Join(t.TempDir(), "hook-events.jsonl")
	blockedTee := NewStreamTee(StreamTeeConfig{EventsPath: hookPath, Enabled: true})
	inHook := make(chan struct{})
	releaseHook := make(chan struct{})
	var hookOnce sync.Once
	blockedTee.beforeWriteHook = func() {
		hookOnce.Do(func() { close(inHook) })
		<-releaseHook
	}
	if !blockedTee.Tee(StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "blocked"}}) {
		t.Fatal("expected blockedTee.Tee to succeed")
	}
	<-inHook

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := blockedTee.Flush(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Flush, got %v", err)
	}

	// Queue a pending Flush while writer is paused, then Close to exercise flushReqCh draining on stopCh.
	flushDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_flush_stop", "flush while closing tee").StartSimple(func() {
		flushDone <- blockedTee.Flush(context.Background())
	})
	closeDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_close_stop", "close tee while hook blocked").StartSimple(func() {
		closeDone <- blockedTee.Close()
	})
	close(releaseHook)

	if err := <-flushDone; err != nil {
		t.Fatalf("concurrent Flush during Close returned error: %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
}

func TestStreamTee_WriteBatchPruneInitAndConfigBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	// 1. ensureWriterInitialized idempotency + blank line skipping + pruneEventsFile malformed/blank/expired/missing.
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.jsonl")
	oldTS := now.Add(-48 * time.Hour).Format(time.RFC3339)
	newTS := now.Format(time.RFC3339)
	rawContent := "\n" +
		"not-json-line\n" +
		`{"seq":1,"timestamp":"` + oldTS + `","hook":"old"}` + "\n" +
		`{"seq":2,"timestamp":"` + newTS + `","hook":"new"}` + "\n"
	mustWriteFile(t, eventsPath, []byte(rawContent))

	tee := NewStreamTee(StreamTeeConfig{
		EventsPath: eventsPath,
		Enabled:    true,
		MaxEvents:  5,
		MaxAge:     time.Hour,
		Now:        func() time.Time { return now },
	})
	tee.ensureWriterInitialized()
	tee.ensureWriterInitialized() // second call hits writerInit guard
	if tee.nextSeq != 3 {
		t.Fatalf("expected nextSeq=3, got %d", tee.nextSeq)
	}
	if err := tee.pruneEventsFile(now); err != nil {
		t.Fatalf("pruneEventsFile failed: %v", err)
	}
	if tee.Snapshot().PrunedEvents < 2 {
		t.Fatalf("expected >= 2 pruned events (malformed + expired), got %d", tee.Snapshot().PrunedEvents)
	}

	// Missing file prune resets lineCount and returns nil.
	missingTee := NewStreamTee(StreamTeeConfig{EventsPath: filepath.Join(dir, "missing.jsonl"), Enabled: true})
	missingTee.lineCount = 9
	if err := missingTee.pruneEventsFile(now); err != nil {
		t.Fatalf("missing pruneEventsFile failed: %v", err)
	}
	if missingTee.lineCount != 0 {
		t.Fatalf("expected lineCount reset to 0, got %d", missingTee.lineCount)
	}

	// Directory as eventsPath fails pruneEventsFile scanner and writeBatch OpenFile.
	dirAsEvents := filepath.Join(dir, "events_dir")
	if err := fileutil.MkdirAll(dirAsEvents, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir events_dir: %v", err)
	}
	dirTee := NewStreamTee(StreamTeeConfig{EventsPath: dirAsEvents, Enabled: true})
	if err := dirTee.pruneEventsFile(now); err == nil {
		t.Fatal("expected error pruning directory eventsPath")
	}
	dirTee.writeBatch([]StreamEvent{{StreamEventCommon: StreamEventCommon{Hook: "zero_ts"}}})
	if dirTee.Snapshot().WriteErrors == 0 {
		t.Fatal("expected write error when eventsPath is a directory")
	}

	// Parent path is a regular file -> MkdirAll error in writeBatch.
	fileBlocker := filepath.Join(dir, "file_blocker")
	mustWriteFile(t, fileBlocker, []byte("x"))
	blockedTee := NewStreamTee(StreamTeeConfig{EventsPath: filepath.Join(fileBlocker, "events.jsonl"), Enabled: true})
	blockedTee.writeBatch([]StreamEvent{{StreamEventCommon: StreamEventCommon{Hook: "blocked_mkdir"}}})
	if blockedTee.Snapshot().WriteErrors == 0 {
		t.Fatal("expected write error when parent is regular file")
	}

	// Unmarshalable metadata triggers json.Marshal error branch in writeBatch.
	marshalPath := filepath.Join(dir, "marshal.jsonl")
	marshalTee := NewStreamTee(StreamTeeConfig{EventsPath: marshalPath, Enabled: true})
	marshalTee.writeBatch([]StreamEvent{{
		StreamEventCommon: StreamEventCommon{
			Hook:     "bad_meta",
			Metadata: map[string]any{"ch": make(chan int)},
		},
	}})
	if marshalTee.Snapshot().WriteErrors == 0 {
		t.Fatal("expected marshal write error")
	}
}

func TestStreamTee_ConfigEnvOverrideAndDefaultLifecycleBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()

	// streamObserverEnvOverride unrecognized value & isStreamObserverConfigured edge cases.
	t.Setenv(streamObserverEnvKey, "unrecognized-token")
	if enabled, explicit := streamObserverEnvOverride(); enabled || explicit {
		t.Fatalf("expected (false, false) for unrecognized env value, got (%v, %v)", enabled, explicit)
	}
	if isStreamObserverConfigured("   ") {
		t.Fatal("blank root must not be configured")
	}

	rootBadFF := t.TempDir()
	mustWriteFile(t, datacell.FeatureFlagsPath(rootBadFF), []byte("{malformed"))
	if isStreamObserverConfigured(rootBadFF) {
		t.Fatal("malformed feature flags must return false")
	}

	rootOtherFF := t.TempDir()
	mustWriteFile(t, datacell.FeatureFlagsPath(rootOtherFF), []byte(`{"flags":[{"name":"other_flag","enabled":true}]}`))
	if isStreamObserverConfigured(rootOtherFF) {
		t.Fatal("unrelated feature flag must not enable stream observer")
	}

	// Default stream tee lifecycle: inactive flush/close, snapshot before/after, cache reuse, blank root.
	CloseDefaultStreamTee()
	t.Cleanup(CloseDefaultStreamTee)
	FlushDefaultStreamTee(time.Second)

	t.Setenv(streamObserverEnvKey, "1")
	projRoot := t.TempDir()
	beforeSnap := DefaultStreamTeeSnapshot(projRoot)
	if !beforeSnap.Enabled || beforeSnap.Enqueued != 0 {
		t.Fatalf("expected enabled empty default snapshot before tee, got %+v", beforeSnap)
	}
	if !TeeHookEvent(projRoot, StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "first"}}) {
		t.Fatal("expected first TeeHookEvent to return true")
	}
	if !TeeHookEvent(projRoot, StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "second"}}) {
		t.Fatal("expected second TeeHookEvent (cache hit) to return true")
	}
	t.Run("empty_root_resolves_cwd", func(t *testing.T) {
		isoRoot := t.TempDir()
		t.Chdir(isoRoot)
		// Without a .zqk marker, ResolveProjectRoot returns "" and TeeHookEvent returns false.
		if TeeHookEvent("", StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "no_marker"}}) {
			t.Fatal("expected false when cwd has no project marker")
		}
		if err := fileutil.MkdirAll(filepath.Join(isoRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir .zqk: %v", err)
		}
		if !TeeHookEvent("", StreamEvent{StreamEventCommon: StreamEventCommon{Hook: "empty_root"}}) {
			t.Fatal("expected TeeHookEvent with empty root to succeed when .zqk exists in cwd")
		}
		FlushDefaultStreamTee(0)
	})
	FlushDefaultStreamTee(2 * time.Second)
	afterSnap := DefaultStreamTeeSnapshot(projRoot)
	if afterSnap.Enqueued < 2 || afterSnap.Written < 2 {
		t.Fatalf("expected >= 2 enqueued & written in default tee snapshot, got %+v", afterSnap)
	}
	CloseDefaultStreamTee()

	// Exercise writeBatch count-prune trigger cleanly.
	prunePath := filepath.Join(dir, "count-prune.jsonl")
	countTee := NewStreamTee(StreamTeeConfig{
		EventsPath: prunePath,
		Enabled:    true,
		MaxEvents:  1,
		Now:        func() time.Time { return now },
	})
	countTee.writeBatch([]StreamEvent{
		{StreamEventCommon: StreamEventCommon{Hook: "h1"}},
		{StreamEventCommon: StreamEventCommon{Hook: "h2"}},
		{StreamEventCommon: StreamEventCommon{Hook: "h3"}},
	})
	if countTee.Snapshot().PrunedEvents == 0 {
		t.Fatal("expected count-based pruning during writeBatch")
	}
}

func TestStreamInterpreter_StateCorruptionMergeAndDetectorBoundaries(t *testing.T) {
	// 1. LoadStreamInterpreterCursor with empty JSON object initializes defaults, and stat error on non-dir parent.
	rootDefaults := t.TempDir()
	mustWriteFile(t, StreamInterpreterCursorPath(rootDefaults), []byte("{}\n"))
	cur, err := LoadStreamInterpreterCursor(rootDefaults, "")
	if err != nil {
		t.Fatalf("load empty-object cursor: %v", err)
	}
	if cur.Schema != StreamInterpreterCursorSchema || cur.ConsumerID != defaultStreamConsumerID || cur.PatternStats == nil || cur.PromotedPolicies == nil {
		t.Fatalf("expected initialized defaults, got %+v", cur)
	}

	// State dir blocked by regular file -> stat/write errors across cursor, recommendations, and writeStreamStateJSON.
	rootBlocked := t.TempDir()
	mustWriteFile(t, paths.StateDirPath(rootBlocked), []byte("blocker"))
	if _, err := LoadStreamInterpreterCursor(rootBlocked, "c1"); err == nil {
		t.Fatal("expected stat error when state dir is regular file")
	}
	if _, err := LoadStreamRecommendationsState(rootBlocked); err == nil {
		t.Fatal("expected stat error for recommendations when state dir is regular file")
	}
	if err := writeStreamStateJSON(rootBlocked, filepath.Join(paths.StateDirPath(rootBlocked), "x.json"), "test", map[string]int{"a": 1}); err == nil {
		t.Fatal("expected EnsureDir error from writeStreamStateJSON")
	}

	// Non-regular target and unmarshalable payload in writeStreamStateJSON.
	rootWriteErr := t.TempDir()
	targetDir := filepath.Join(paths.StateDirPath(rootWriteErr), "dir-target")
	if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dir-target: %v", err)
	}
	if err := writeStreamStateJSON(rootWriteErr, targetDir, "cursor", map[string]int{"a": 1}); err == nil {
		t.Fatal("expected non-regular target error")
	}
	if err := writeStreamStateJSON(rootWriteErr, filepath.Join(paths.StateDirPath(rootWriteErr), "bad.json"), "cursor", make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}

	// 2. loadStreamInterpreterState merges promoted policies from recommendations into cursor.
	rootMerge := t.TempDir()
	recDoc := StreamRecommendationsState{
		Schema: StreamRecommendationsSchema,
		PromotedPolicies: map[string]PromotedPolicy{
			"pat_merged": {PatternID: "pat_merged", PolicyID: "POL-MERGED"},
		},
		Recommendations: []StreamRecommendation{
			{
				PatternID:     "pat_accept",
				Occurrences:   5,
				AcceptedCount: 2,
				EvidenceSeqs:  []int64{10, 11},
			},
		},
	}
	recBytes, err := json.Marshal(recDoc)
	if err != nil {
		t.Fatalf("marshal recDoc: %v", err)
	}
	mustWriteFile(t, StreamRecommendationsPath(rootMerge), recBytes)

	mergedCur, mergedState, err := loadStreamInterpreterState(rootMerge, defaultStreamConsumerID)
	if err != nil {
		t.Fatalf("loadStreamInterpreterState failed: %v", err)
	}
	if _, ok := mergedCur.PromotedPolicies["pat_merged"]; !ok {
		t.Fatalf("expected pat_merged copied into cursor, got %+v", mergedCur.PromotedPolicies)
	}
	if len(mergedState.Recommendations) != 1 {
		t.Fatalf("expected 1 recommendation, got %+v", mergedState.Recommendations)
	}

	// MarkRecommendationAccepted when cursor has no PatternStats entry yet (hits counter == nil branch).
	accepted, promoted, err := MarkRecommendationAccepted(rootMerge, "pat_accept", 1)
	if err != nil {
		t.Fatalf("MarkRecommendationAccepted failed: %v", err)
	}
	if !accepted.Accepted || !promoted {
		t.Fatalf("expected accepted & promoted, got accepted=%v promoted=%v", accepted.Accepted, promoted)
	}
}

func TestStreamInterpreter_PromoteAndCorruptStateBoundaries(t *testing.T) {
	recDoc := StreamRecommendationsState{
		Schema: StreamRecommendationsSchema,
		Recommendations: []StreamRecommendation{
			{
				PatternID:     "pat_accept",
				Occurrences:   5,
				AcceptedCount: 2,
				EvidenceSeqs:  []int64{10, 11},
			},
		},
	}
	recBytes, err := json.Marshal(recDoc)
	if err != nil {
		t.Fatalf("marshal recDoc: %v", err)
	}

	// PromotePatternToPolicy when recommendations state has higher Occurrences & AcceptedCount than cursor.
	rootPromote := t.TempDir()
	mustWriteFile(t, StreamRecommendationsPath(rootPromote), recBytes)
	pol, err := PromotePatternToPolicy(rootPromote, "pat_accept", "", "keep clean")
	if err != nil {
		t.Fatalf("PromotePatternToPolicy failed: %v", err)
	}
	if pol.Occurrences != 5 || pol.Accepted != 2 {
		t.Fatalf("expected occ=5 acc=2 from state recommendation, got %+v", pol)
	}

	// Corrupted cursor & recommendations error paths in MarkRecommendationAccepted / PromotePatternToPolicy / loadStreamInterpreterState.
	rootCorruptRec := t.TempDir()
	mustWriteFile(t, StreamRecommendationsPath(rootCorruptRec), []byte("{corrupt"))
	if _, _, err := loadStreamInterpreterState(rootCorruptRec, "c1"); err == nil {
		t.Fatal("expected error loading corrupt recommendations")
	}
	if _, _, err := MarkRecommendationAccepted(rootCorruptRec, "p", 1); err == nil {
		t.Fatal("expected error marking accepted with corrupt recommendations")
	}
	if _, err := PromotePatternToPolicy(rootCorruptRec, "p", "POL-1", "r"); err == nil {
		t.Fatal("expected error promoting with corrupt recommendations")
	}

	rootCorruptCur := t.TempDir()
	mustWriteFile(t, StreamInterpreterCursorPath(rootCorruptCur), []byte("{corrupt"))
	if _, _, err := MarkRecommendationAccepted(rootCorruptCur, "p", 1); err == nil {
		t.Fatal("expected error marking accepted with corrupt cursor")
	}
	if _, err := PromotePatternToPolicy(rootCorruptCur, "p", "POL-1", "r"); err == nil {
		t.Fatal("expected error promoting with corrupt cursor")
	}
}

func TestStreamInterpreter_DetectorsOffsetsAndNonRegularBoundaries(t *testing.T) {
	ctx := context.Background()

	// recordStreamDetectorMatch with default threshold, AcceptedCount carry-over, and PromotedPolicies marking.
	cursor := &StreamInterpreterCursor{
		PatternStats: map[string]*PatternCounter{},
		PromotedPolicies: map[string]PromotedPolicy{
			"pat_cov": {PatternID: "pat_cov", PolicyID: "POL-COV"},
		},
	}
	recMap := map[string]StreamRecommendation{}
	cand := &PatternCounter{Occurrences: DefaultStruggleDetectionThreshold, AcceptedCount: 2, EvidenceSeqs: []int64{1, 2, 3}}
	recordStreamDetectorMatch("pat_cov", &DetectorMatch{
		RecommendedCommand: "run check",
		Why:                "threshold default",
		Threshold:          0,
	}, cand, cursor, recMap, time.Now().UTC().Format(time.RFC3339))
	gotRec := recMap["pat_cov"]
	if !gotRec.Accepted || !gotRec.PolicyCovered || gotRec.PolicyID != "POL-COV" {
		t.Fatalf("expected accepted & policy-covered recommendation, got %+v", gotRec)
	}

	// streamOffsetMatchesCursor with lastSeq <= 0 and with malformed preceding JSON line.
	streamFile := filepath.Join(t.TempDir(), "offset.jsonl")
	line := "not-json\n"
	mustWriteFile(t, streamFile, []byte(line))
	f, err := fileutil.OpenFile(streamFile, fileutil.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open streamFile: %v", err)
	}
	if !streamOffsetMatchesCursor(f, int64(len(line)), 0) {
		t.Fatal("expected true when lastSeq <= 0 on newline boundary")
	}
	if !streamOffsetMatchesCursor(f, int64(len(line)), 5) {
		t.Fatal("expected true when preceding line is malformed JSON")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close streamFile: %v", err)
	}
	if _, err := seekIncrementalStreamStart(f, 100, 50, 0); err != nil {
		t.Fatalf("expected nil when streamOffsetMatchesCursor fails on closed file, got %v", err)
	}
	if _, err := readIncrementalStreamEvents(ctx, filepath.Join(t.TempDir(), "missing.jsonl"), 10, 0, 0, 5); err == nil {
		t.Fatal("expected open error from readIncrementalStreamEvents on missing file")
	}

	// Non-regular cursor, recommendations, and events stream paths fail closed.
	rootDirTargets := t.TempDir()
	for _, dirPath := range []string{
		StreamInterpreterCursorPath(rootDirTargets),
		StreamRecommendationsPath(rootDirTargets),
	} {
		if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", dirPath, err)
		}
	}
	if _, err := LoadStreamInterpreterCursor(rootDirTargets, "c1"); err == nil {
		t.Fatal("expected non-regular cursor error")
	}
	if _, err := LoadStreamRecommendationsState(rootDirTargets); err == nil {
		t.Fatal("expected non-regular recommendations error")
	}
	if _, err := InterpretStream(ctx, t.TempDir(), StreamInterpreterOptions{EventsPath: rootDirTargets}); err == nil {
		t.Fatal("expected non-regular events stream error")
	}
	cancelInterpCtx, cancelInterp := context.WithCancel(ctx)
	cancelInterp()
	if _, err := InterpretStream(cancelInterpCtx, t.TempDir(), StreamInterpreterOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from InterpretStream, got %v", err)
	}
}

func TestStreamInterpreter_DetectorsSanitizationAndCustomRunBoundaries(t *testing.T) {
	ctx := context.Background()

	// Built-in detector edge branches + sanitizeRecommendationText secret redaction.
	bDet := barePromoteLoopDetector{}
	if m := bDet.Detect(StreamEventRecord{Command: "echo", Args: "promote-flag", StreamEventCommon: StreamEventCommon{ToolName: "shell"}}, &PatternCounter{Occurrences: 1}); m != nil {
		t.Fatalf("expected nil match when neither 'object promote' nor command contains promote, got %+v", m)
	}
	if m := bDet.Detect(StreamEventRecord{Command: "object promote", Args: "no-id-here"}, &PatternCounter{Occurrences: 3}); m == nil || m.TargetID != "<id>" {
		t.Fatalf("expected fallback <id> target, got %+v", m)
	}

	lgDet := lifecycleGuardBlindRetryDetector{}
	if m := lgDet.Detect(StreamEventRecord{Command: "object requirements", Args: "GOAL-1"}, &PatternCounter{Occurrences: 1}); m != nil {
		t.Fatalf("expected nil match for object requirements command, got %+v", m)
	}
	if m := lgDet.Detect(StreamEventRecord{Command: "object promote", StreamEventCommon: StreamEventCommon{Decision: "deny", Reason: "lifecycle transition guard rejected"}}, &PatternCounter{Occurrences: 3}); m == nil || m.TargetID != "<id>" {
		t.Fatalf("expected fallback <id> target on lifecycle rejection, got %+v", m)
	}

	if got := sanitizeRecommendationText(""); got != "" {
		t.Fatalf("expected empty sanitized text, got %q", got)
	}
	fakeTok := "ghp_" + strings.Repeat("A", 36)
	sanitized := sanitizeRecommendationText("token=" + fakeTok)
	if strings.Contains(sanitized, fakeTok) {
		t.Fatalf("expected secret token redacted, got %q", sanitized)
	}

	streamFile := filepath.Join(t.TempDir(), "custom.jsonl")
	mustWriteFile(t, streamFile, []byte("not-json\n"))
	if _, err := InterpretStream(ctx, t.TempDir(), StreamInterpreterOptions{
		EventsPath: filepath.Join(t.TempDir(), strings.Repeat("x", 300)),
	}); err == nil {
		t.Fatal("expected stat error for overlong eventsPath")
	}
	if _, err := InterpretStream(ctx, t.TempDir(), StreamInterpreterOptions{
		EventsPath: streamFile,
		Detectors:  []StreamDetector{customStreamDetector{id: "custom", match: &DetectorMatch{RecommendedCommand: "ok", Why: "w"}}},
	}); err != nil {
		t.Fatalf("InterpretStream custom detector failed: %v", err)
	}
}

func TestExtractorQueryPopulateSemanticAndGoExtractorBoundaries(t *testing.T) {
	// 1. Extractor: panic recovery, parse error aggregation, unreadable file, collect error, cancelled wait.
	memFS := fstest.MapFS{
		"a.go": &fstest.MapFile{Data: []byte("package p\nfunc A() {}\n")},
	}
	if _, err := ExtractFromDir(context.Background(), memFS, ".", []Extractor{panicExtractor{}}); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("expected panic error from ExtractFromDir, got %v", err)
	}
	resErr, err := ExtractFromDir(context.Background(), memFS, ".", []Extractor{failingExtractor{err: errors.New("parse boom")}})
	if err != nil {
		t.Fatalf("unexpected error with failingExtractor: %v", err)
	}
	if len(resErr.Errors) != 1 || !strings.Contains(resErr.Errors[0].Msg, "parse boom") {
		t.Fatalf("expected 1 parse error aggregated, got %+v", resErr.Errors)
	}

	_, readErrs := extractFileWorker(context.Background(), failingOpenFS{inner: memFS, failName: "a.go"}, "a.go", GoExtractor{})
	if len(readErrs) != 1 || !strings.Contains(readErrs[0].Msg, "synthetic open failure") {
		t.Fatalf("expected read error from extractFileWorker, got %+v", readErrs)
	}
	if _, err := ExtractFromDir(context.Background(), memFS, "does-not-exist", []Extractor{GoExtractor{}}); err == nil {
		t.Fatal("expected error walking missing dir")
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var stuckWG sync.WaitGroup
	stuckWG.Add(1)
	if err := waitForExtraction(cancelCtx, &stuckWG); !errors.Is(err, context.Canceled) {
		stuckWG.Done()
		t.Fatalf("expected context.Canceled from waitForExtraction, got %v", err)
	}
	stuckWG.Done()

	// 2. Query: nil ctx, unparseable Go file, kind mismatch, hidden dir skip, duplicate tokens.
	qRoot := t.TempDir()
	mustWriteFile(t, filepath.Join(qRoot, "pkg", "broken.go"), []byte("package broken\nfunc BrokenTarget( {"))
	mustWriteFile(t, filepath.Join(qRoot, "pkg", "good.go"), []byte("package good\ntype GoodInterface interface{ Run() }\nfunc BrokenTarget() {}\n"))
	mustWriteFile(t, filepath.Join(qRoot, "pkg", ".hidden", "skip.go"), []byte("package skip\nfunc HiddenTarget() {}\n"))

	ents, err := Search(nil, Query{Root: qRoot, Name: "BrokenTarget", Kind: "struct"}) //nolint:staticcheck // intentional nil-context safety test
	if err != nil {
		t.Fatalf("Search with nil ctx failed: %v", err)
	}
	if len(ents) != 0 {
		t.Fatalf("expected 0 struct matches for function BrokenTarget, got %+v", ents)
	}
	if _, err := Search(cancelCtx, Query{Root: qRoot, Path: "pkg/good.go"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Search, got %v", err)
	}
	// Fallback root without default src dirs + cancelled ctx exercises collectQueryFiles ctx check.
	fallbackRoot := t.TempDir()
	mustWriteFile(t, filepath.Join(fallbackRoot, "root.go"), []byte("package main\nfunc RootTarget() {}\n"))
	if _, err := collectQueryFiles(cancelCtx, fallbackRoot, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from collectQueryFiles fallback root, got %v", err)
	}
	t.Run("search_default_empty_root", func(t *testing.T) {
		t.Chdir(fallbackRoot)
		found, err := Search(context.Background(), Query{Name: "RootTarget"})
		if err != nil || len(found) != 1 {
			t.Fatalf("expected 1 match with default root, found=%+v err=%v", found, err)
		}
	})
	if _, err := collectGoFiles(context.Background(), filepath.Join(qRoot, "nonexistent")); err == nil {
		t.Fatal("expected error collecting Go files from nonexistent dir")
	}
	toks := SearchTokens("alpha beta alpha gamma delta epsilon zeta")
	if len(toks) != 5 {
		t.Fatalf("expected 5 deduped capped tokens, got %v", toks)
	}

	// 3. GoExtractor: cancelled ctx, empty FuncDecl/TypeSpec names, InterfaceType kind.
	if _, err := (GoExtractor{}).ExtractFile(cancelCtx, "x.go", []byte("package x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from GoExtractor.ExtractFile, got %v", err)
	}
	fset := token.NewFileSet()
	if ent := entityFromFuncDecl(fset, "x.go", "p", &ast.FuncDecl{Name: ast.NewIdent(""), Type: &ast.FuncType{}}, nil); ent != nil {
		t.Fatalf("expected nil entity for unnamed FuncDecl, got %+v", ent)
	}
	if ent := entityFromTypeSpec(fset, "x.go", "p", &ast.TypeSpec{Name: ast.NewIdent(""), Type: &ast.InterfaceType{}}, nil); ent != nil {
		t.Fatalf("expected nil entity for unnamed TypeSpec, got %+v", ent)
	}
	ifaceEnt := entityFromTypeSpec(fset, "x.go", "p", &ast.TypeSpec{Name: ast.NewIdent("Runner"), Type: &ast.InterfaceType{Methods: &ast.FieldList{}}}, nil)
	if ifaceEnt == nil || ifaceEnt.Kind != entityKindInterface {
		t.Fatalf("expected interface entity, got %+v", ifaceEnt)
	}
}

func TestGraphPopulateSemanticSchemaLockAndCoachBoundaries(t *testing.T) {
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// Graph populate: node/edge error recording, cancelled ctx, batch panic & cancel fallback, unknown target.
	mockConn := &mockGraphConn{FailOp: "create_node"}
	popOut := &PopulateResult{}
	if err := writeEntityNodesAndEdges(context.Background(), mockConn, []provider.Node{{ID: "n1"}}, []provider.Edge{{FromID: "a", ToID: "b", Type: EdgeCalls}}, popOut); err != nil {
		t.Fatalf("writeEntityNodesAndEdges unexpected error: %v", err)
	}
	if len(popOut.Errors) != 1 {
		t.Fatalf("expected 1 node creation error recorded, got %+v", popOut.Errors)
	}
	if err := writeEntityNodesAndEdges(cancelCtx, &mockGraphConn{}, []provider.Node{{ID: "n1"}}, nil, &PopulateResult{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on node loop, got %v", err)
	}
	if err := writeEntityNodesAndEdges(cancelCtx, &mockGraphConn{}, nil, []provider.Edge{{FromID: "a", ToID: "b"}}, &PopulateResult{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on edge loop, got %v", err)
	}

	panicBatch := &boundaryBatchConn{panicBatch: true}
	popRes, err := PopulateBatch(context.Background(), panicBatch, &ExtractResult{
		Entities: []Entity{{Kind: "function", Name: "F", File: "a.go", Line: 1, Calls: []string{"MissingTarget"}}},
	}, "ext1")
	if err != nil || popRes.NodesCreated == 0 {
		t.Fatalf("expected fallback Populate after batch panic, res=%+v err=%v", popRes, err)
	}

	blockCtx, blockCancel := context.WithCancel(context.Background())
	blockedBatch := &boundaryBatchConn{
		blockCh:   make(chan struct{}),
		enteredCh: make(chan struct{}),
	}
	goroutinelabels.NewGoroutine("test_batch_cancel", "cancel blocked batch").StartSimple(func() {
		<-blockedBatch.enteredCh
		blockCancel()
		close(blockedBatch.blockCh)
	})
	_, fallback := executePopulateBatchChunks(blockCtx, blockedBatch, []provider.Operation{{Type: "create_node", Data: provider.Node{ID: "n1"}}})
	if !fallback {
		t.Fatal("expected fallback=true when batch context cancelled")
	}

	// 5. Semantic enhancer: storageProvider cache wrap, cancelled Enhance/waitSemanticWorkers/pulse, partial errors.
	enhancer := NewSemanticEnhancer(context.Background(), &mockLLMClient{intentReturn: "ok", embeddingReturn: []float32{1}}, stubStorageProvider{})
	if enhancer == nil || enhancer.client == nil {
		t.Fatal("expected non-nil SemanticEnhancer with storage cache")
	}
	if err := enhancer.Enhance(cancelCtx, &ExtractResult{Entities: []Entity{{Kind: "function", Name: "F", File: "f.go"}}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Enhance, got %v", err)
	}
	var semWG sync.WaitGroup
	semWG.Add(1)
	if err := waitSemanticWorkers(cancelCtx, &semWG); !errors.Is(err, context.Canceled) {
		semWG.Done()
		t.Fatalf("expected context.Canceled from waitSemanticWorkers, got %v", err)
	}
	semWG.Done()
	stopPulse := startSemanticActivityPulse(cancelCtx)
	stopPulse()

	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	if err := evaluateSemanticErrors(logger, []error{errors.New("single failure")}, 3); err != nil {
		t.Fatalf("expected partial failure (<=50%%) to return nil, got %v", err)
	}

	// 6. Stream schema, lock helper, and coach WriteCachedTips error.
	if cloneStreamMetadataMap(nil) != nil {
		t.Fatal("expected nil from cloneStreamMetadataMap(nil)")
	}
	unlock, err := lockObserverStreamFiles("", filepath.Join(t.TempDir(), "s.jsonl"))
	if err != nil {
		t.Fatalf("lockObserverStreamFiles failed: %v", err)
	}
	unlock()

	coachBlockedRoot := t.TempDir()
	mustWriteFile(t, paths.StateDirPath(coachBlockedRoot), []byte("blocker"))
	if err := WriteCachedTips(coachBlockedRoot, []string{"tip"}); err == nil {
		t.Fatal("expected WriteCachedTips error when state dir is regular file")
	}
}
