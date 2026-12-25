package resourcehygiene

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

type stubCloser struct {
	err error
}

func (s *stubCloser) Close() error {
	return s.err
}

func writeResourceFile(t *testing.T, path string, data []byte, age time.Duration) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	if age > 0 {
		ts := time.Now().UTC().Add(-age)
		if err := fileutil.Chtimes(path, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s): %v", path, err)
		}
	}
}

func newTempZQKRoot(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	return root, filepath.Join(root, paths.ProjectDataDir)
}

func holdExclusiveLockForTest(t *testing.T, lockPath string) {
	t.Helper()
	fh, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("open %s: %v", lockPath, err)
	}
	if flockErr := syscallutil.FileFlock(fh, syscallutil.LockEx|syscallutil.LockNB); flockErr != nil {
		if closeErr := fh.Close(); closeErr != nil {
			t.Logf("close after flock error: %v", closeErr)
		}
		t.Fatalf("flock %s: %v", lockPath, flockErr)
	}
	t.Cleanup(func() {
		if unlockErr := syscallutil.FileFlock(fh, syscallutil.LockUn); unlockErr != nil {
			t.Logf("unlock %s: %v", lockPath, unlockErr)
		}
		if closeErr := fh.Close(); closeErr != nil {
			t.Logf("close %s: %v", lockPath, closeErr)
		}
	})
}

func chmodWithRestore(t *testing.T, path string, mode, restore fileutil.FileMode) {
	t.Helper()
	if err := fileutil.Chmod(path, mode); err != nil {
		t.Fatalf("Chmod %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(path, restore); err != nil {
			t.Logf("restore Chmod %s: %v", path, err)
		}
	})
}

func TestStreamCompaction_HelpersAndNoOps(t *testing.T) {
	t.Parallel()

	if kind, ok := streamKindFromSlashPath("/repo/.zqk/streams/base_metric/seg.jsonl"); !ok || kind != "base_metric" {
		t.Fatalf("unexpected streamKindFromSlashPath result: %q %v", kind, ok)
	}
	for _, bad := range []string{"", "/repo/.zqk/other/a/b", "/repo/.zqk/streams/only", "/repo/.zqk/streams//seg"} {
		if _, ok := streamKindFromSlashPath(bad); ok {
			t.Fatalf("expected streamKindFromSlashPath(%q) to be false", bad)
		}
	}
	if isStreamSegmentFile(".tmp-seg.jsonl") || isStreamSegmentFile("seg.lock") {
		t.Fatalf("expected temp/lock names to not be stream segment files")
	}
	if !isStreamSegmentFile("a_stream.json") || !isStreamSegmentFile("legacy.jsonl") {
		t.Fatalf("expected valid stream segment names to match")
	}
	if res, err := compactMetricStreams("", 100, 50, false, nil); err != nil || res.BytesBefore != 0 {
		t.Fatalf("expected empty dir no-op, got %+v err=%v", res, err)
	}
	missing := filepath.Join(t.TempDir(), "missing-streams")
	if res, err := compactMetricStreams(missing, 100, 50, false, nil); err != nil || res.BytesBefore != 0 {
		t.Fatalf("expected missing dir no-op, got %+v err=%v", res, err)
	}
}

func TestStreamCompaction_BudgetResidualAndProtectedOverflow(t *testing.T) {
	t.Parallel()

	streamsDir := filepath.Join(t.TempDir(), paths.ProjectDataDir, paths.StreamsDir)
	segA := filepath.Join(streamsDir, "base_metric", "seg_a.jsonl")
	segB := filepath.Join(streamsDir, "command_metric", "seg_b.jsonl")
	segSkip := filepath.Join(streamsDir, "base_metric", "seg_skip.jsonl")
	topFile := filepath.Join(streamsDir, "top_level.jsonl")
	line := `{"event":"metric","payload":"0123456789012345678901234567890123456789"}` + "\n"
	writeResourceFile(t, segA, []byte(strings.Repeat(line, 5)), 2*time.Hour)
	writeResourceFile(t, segB, []byte(strings.Repeat(line, 5)), 1*time.Hour)
	writeResourceFile(t, segSkip, []byte(strings.Repeat(line, 2)), 30*time.Minute)
	writeResourceFile(t, topFile, []byte(line), 0)

	skip := map[string]bool{segSkip: true}
	dryRes, err := compactMetricStreams(streamsDir, 120, 0, true, skip)
	if err != nil || dryRes.BytesReclaimed <= 0 {
		t.Fatalf("compactMetricStreams dryRun unexpected: res=%+v err=%v", dryRes, err)
	}

	// Single oversized line: preserved when removeIfEmpty=false, removed when removeIfEmpty=true.
	bigLineSeg := filepath.Join(streamsDir, "base_metric", "single_big.jsonl")
	writeResourceFile(t, bigLineSeg, []byte(`{"big":"`+strings.Repeat("x", 200)+`"}`+"\n"), 0)
	if freed, removed, err := compactJSONLFileToTailBudget(bigLineSeg, 50, 0, false, false); err != nil || freed != 0 || removed {
		t.Fatalf("expected oversized single line preserved, got freed=%d removed=%v err=%v", freed, removed, err)
	}
	if freed, removed, err := compactJSONLFileToTailBudget(bigLineSeg, 50, 0, false, true); err != nil || !removed || freed == 0 {
		t.Fatalf("expected oversized single line removed, got freed=%d removed=%v err=%v", freed, removed, err)
	}
	if freed, removed, err := compactJSONLFileToTailBudget(bigLineSeg, 50, 0, false, true); err != nil || freed != 0 || removed {
		t.Fatalf("expected missing file no-op, got freed=%d removed=%v err=%v", freed, removed, err)
	}

	// Direct residual largest-first pass exercises size/modTime/path sorting and break/continue guards.
	resA := filepath.Join(streamsDir, "base_metric", "res_a.jsonl")
	resB := filepath.Join(streamsDir, "command_metric", "res_b.jsonl")
	writeResourceFile(t, resA, []byte(strings.Repeat(line, 4)), 2*time.Hour)
	writeResourceFile(t, resB, []byte(strings.Repeat(line, 2)), 1*time.Hour)
	state := &metricStreamCompactionState{
		res:          &StreamCompactionResult{},
		totalBytes:   int64(len(line) * 6),
		compactedSet: make(map[string]bool),
	}
	cands := []metricStreamCandidate{
		{path: resA, kind: "base_metric", size: int64(len(line) * 4), modTime: time.Now().Add(-2 * time.Hour)},
		{path: resB, kind: "command_metric", size: int64(len(line) * 2), modTime: time.Now().Add(-1 * time.Hour)},
		{path: filepath.Join(streamsDir, "base_metric", "zero.jsonl"), size: 0},
	}
	if err := state.compactResidualLargestFirst(cands, int64(len(line)*2)); err != nil {
		t.Fatalf("compactResidualLargestFirst failed: %v", err)
	}

	// Protected audit stream exceeding budget forces eviction of remaining compactable segments.
	auditSeg := filepath.Join(streamsDir, "audit_event", "audit_001.jsonl")
	writeResourceFile(t, auditSeg, []byte(strings.Repeat(line, 10)), 0)
	liveRes, err := compactMetricStreams(streamsDir, 100, 120, false, skip)
	if err != nil || liveRes.FilesEvicted == 0 {
		t.Fatalf("expected compactable segments evicted, got res=%+v err=%v", liveRes, err)
	}
	if _, statErr := fileutil.Stat(auditSeg); statErr != nil {
		t.Fatalf("protected audit stream must never be evicted: %v", statErr)
	}
}

func TestStreamChainTipsGC_AndBestEffortHelpers(t *testing.T) {
	t.Parallel()

	if isUnderStreamChainTipsDir("", "/a") || isUnderStreamChainTipsDir("/a", "") || isUnderStreamChainTipsDir("/zqk", "/other/path") {
		t.Fatalf("expected invalid stream chain tip paths to return false")
	}
	if isOrphanedStreamChainTip("", "/a") || isOrphanedStreamChainTip("/zqk", "/zqk/state/stream_chain_tips/bad.txt") {
		t.Fatalf("expected invalid orphan tip checks to return false")
	}
	if isRealDir(filepath.Join(t.TempDir(), "nonexistent")) {
		t.Fatalf("expected missing dir isRealDir=false")
	}

	zqkDir := filepath.Join(t.TempDir(), paths.ProjectDataDir)
	tipPath := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir, "base_metric", "seg_001.jsonl.tip")
	writeResourceFile(t, tipPath, []byte(`{"tip":"abc"}`), 0)
	if !isOrphanedStreamChainTip(zqkDir, tipPath) {
		t.Fatalf("expected orphan tip without backing segment to return true")
	}
	segPath := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "seg_001.jsonl")
	writeResourceFile(t, segPath, []byte("{}\n"), 0)
	if isOrphanedStreamChainTip(zqkDir, tipPath) {
		t.Fatalf("expected live tip with backing segment to return false")
	}
	unlinkStreamChainTipSidecar(segPath)
	if _, err := fileutil.Stat(tipPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected unlinkStreamChainTipSidecar to remove tip, err=%v", err)
	}
	unlinkStreamChainTipSidecar("invalid-no-streams-marker")
	removeFileBestEffort(filepath.Join(t.TempDir(), "absent-file"))

	closeCloserBestEffort(nil)
	closeCloserBestEffort(&stubCloser{})
	closeCloserBestEffort(&stubCloser{err: errors.New("close err")})
}

func TestReaper_HelpersAndSelectRetainedLines(t *testing.T) {
	t.Parallel()

	if got := relativeReapPath("/root/sub", "/root/sub/a.log"); got != "a.log" {
		t.Fatalf("unexpected relativeReapPath: %q", got)
	}
	if got := relativeReapPath("relative", "/abs/path"); got != "/abs/path" {
		t.Fatalf("expected fallback path on Rel failure, got %q", got)
	}
	if got := selectRetainedLogLines(nil); got != nil {
		t.Fatalf("expected nil for empty lines, got %v", got)
	}
	if got := selectRetainedLogLines([]string{"one"}); got != nil {
		t.Fatalf("expected nil for single line, got %v", got)
	}
	if got := selectRetainedLogLines([]string{"a", "b", "c"}); len(got) != 1 || got[0] != "c" {
		t.Fatalf("expected last line for <=100 lines, got %v", got)
	}
	if got := selectRetainedLogLines(make([]string, 200)); len(got) != 100 {
		t.Fatalf("expected half lines for 101..10000, got %d", len(got))
	}
	if got := selectRetainedLogLines(make([]string, 10050)); len(got) != 10000 {
		t.Fatalf("expected 10000 lines for >10000, got %d", len(got))
	}
}

func TestReaper_LocksRetentionAndExecuteHygiene(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	heldLock := filepath.Join(zqkDir, "locks", "held.lock")
	writeResourceFile(t, heldLock, []byte(""), 48*time.Hour)
	holdExclusiveLockForTest(t, heldLock)

	casLock := filepath.Join(zqkDir, ".cas_sweep.lock")
	writeResourceFile(t, casLock, []byte(""), 30*time.Second)

	foreignDaemonLock := filepath.Join(zqkDir, paths.StateDir, "daemon_locks", "foreign.lock")
	writeResourceFile(t, foreignDaemonLock, []byte("pid: 9999999\nproject_root: /some/other/project\n"), 0)

	bigLog := filepath.Join(zqkDir, paths.LogsDir, "worker.log")
	var sb strings.Builder
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&sb, "line-%03d-payload-padding-to-exceed-threshold\n", i)
	}
	writeResourceFile(t, bigLog, []byte(sb.String()), 0)
	writeResourceFile(t, filepath.Join(zqkDir, paths.LogsDir, "skip.pid"), []byte("123\n"), 48*time.Hour)
	writeResourceFile(t, filepath.Join(zqkDir, paths.LogsDir, "state", "ignored.log"), []byte("skip\n"), 48*time.Hour)

	writeResourceFile(t, filepath.Join(root, "zqk-test-bin.out"), []byte("artifact"), 48*time.Hour)
	writeResourceFile(t, filepath.Join(zqkDir, "scorecards", "missing_target.json"), []byte(`{"source_file":"pkg/does_not_exist.go"}`), 48*time.Hour)
	streamSeg := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "seg.jsonl")
	writeResourceFile(t, streamSeg, []byte(strings.Repeat(`{"m":1,"pad":"0123456789"}`+"\n", 10)), 2*time.Hour)

	opts := HygieneOptions{
		ReapLocks:          true,
		ReapTemp:           true,
		EnforceRetention:   true,
		ReapScorecards:     true,
		ReapMetrics:        true,
		ReapProcesses:      true,
		SweepRootArtifacts: true,
		DryRun:             true,
		LockThreshold:      5 * time.Second,
		TempThreshold:      time.Hour,
		LogMaxAge:          24 * time.Hour,
		LogMaxSize:         512,
		MetricsMaxAge:      24 * time.Hour,
		RootArtifactMinAge: time.Hour,
	}
	dryReport, err := ExecuteHygiene(root, opts)
	if err != nil {
		t.Fatalf("ExecuteHygiene dry failed: %v", err)
	}
	if dryReport.LocksReaped < 2 || dryReport.LogsPruned < 1 || dryReport.RootArtifactsReaped < 1 {
		t.Fatalf("expected reaped counts in dry report, got %+v", dryReport)
	}

	opts.DryRun = false
	liveReport, err := ExecuteHygiene(root, opts)
	if err != nil {
		t.Fatalf("ExecuteHygiene live failed: %v", err)
	}
	if liveReport.LocksReaped < 2 || liveReport.LogsPruned < 1 {
		t.Fatalf("expected live reaped locks and pruned logs, got %+v", liveReport)
	}
	if _, statErr := fileutil.Stat(heldLock); statErr != nil {
		t.Fatalf("expected actively flocked lock to remain preserved: %v", statErr)
	}
	if _, statErr := fileutil.Stat(casLock); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected aged .cas_sweep.lock to be reaped, err=%v", statErr)
	}
}

func TestTelemetry_AndReapLeasedWakeHooks(t *testing.T) {
	now := time.Now().UTC()
	defaultCutoff := now.Add(-1 * time.Hour)
	if got := lockStaleCutoff(".cas_sweep.lock", now, defaultCutoff); !got.Equal(defaultCutoff) {
		t.Fatalf("expected defaultCutoff when earlier than 15s")
	}
	recentCutoff := now.Add(-5 * time.Second)
	if got := lockStaleCutoff(".cas_sweep.lock", now, recentCutoff); !got.Before(recentCutoff) {
		t.Fatalf("expected 15s cutoff when earlier than defaultCutoff")
	}
	if isLockUnheldOrDead(filepath.Join(t.TempDir(), "absent.lock"), false) {
		t.Fatalf("expected absent lock to return false")
	}

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	foreignLock := filepath.Join(zqkDir, paths.StateDir, "daemon_locks", "d.lock")
	writeResourceFile(t, foreignLock, []byte("pid: 9999999\nproject_root: /other/root\n"), 0)

	schedHeldLock := filepath.Join(zqkDir, paths.SchedulerDir, "locks", "job.lock")
	writeResourceFile(t, schedHeldLock, []byte(fmt.Sprintf(`{"pid":1,"created_at":"%s"}`, now.Add(-2*time.Hour).Format(time.RFC3339))), 2*time.Hour)

	liveHeld := filepath.Join(zqkDir, "locks", "active.lock")
	writeResourceFile(t, liveHeld, []byte(""), 2*time.Hour)
	holdExclusiveLockForTest(t, liveHeld)

	report, err := InspectIOResources(context.Background(), root)
	if err != nil || report.ForeignLocksCount != 1 {
		t.Fatalf("expected ForeignLocksCount=1, got %d err=%v", report.ForeignLocksCount, err)
	}

	origKill := killProcessHook
	t.Cleanup(func() { killProcessHook = origKill })
	var signaledPID int
	killProcessHook = func(pid int, sig syscall.Signal) error {
		signaledPID = pid
		return errors.New("simulated signal error")
	}
	signalProcessBestEffort(4242, syscall.SIGTERM)
	if signaledPID != 4242 {
		t.Fatalf("expected signalProcessBestEffort to call hook with 4242, got %d", signaledPID)
	}
	removeWakeLeaseBestEffort(root, 4242)
	if cnt, reaped := reapProjectLeasedWakeProcesses(root, 1, nil, nil, map[int]struct{}{}, false); cnt != 0 || len(reaped) != 0 {
		t.Fatalf("expected 0 wake leases reaped on empty root, got %d %v", cnt, reaped)
	}
	if err := process.RemoveWakeLease(root, 999999); err != nil {
		t.Logf("RemoveWakeLease nonexistent: %v", err)
	}
}

func TestFileBudgets_HealthSummaryAndLogsFallback(t *testing.T) {
	t.Parallel()

	if err := PersistStewardHealthSummary("", &StewardHealthSummary{}); err != nil {
		t.Fatalf("expected nil on empty root, got %v", err)
	}
	if err := PersistStewardHealthSummary(t.TempDir(), nil); err != nil {
		t.Fatalf("expected nil on nil summary, got %v", err)
	}
	if got, err := LoadStewardHealthSummary(""); err != nil || got != nil {
		t.Fatalf("expected nil, nil on empty root load, got %v %v", got, err)
	}

	root := t.TempDir()
	want := &StewardHealthSummary{
		CapturedAt:          time.Now().UTC().Format(time.RFC3339),
		TotalZqkFiles:       3,
		TotalZqkBytes:       1024,
		TotalFilesReclaimed: 1,
		TotalBytesReclaimed: 256,
	}
	if err := PersistStewardHealthSummary(root, want); err != nil {
		t.Fatalf("PersistStewardHealthSummary failed: %v", err)
	}
	if got, err := LoadStewardHealthSummary(root); err != nil || got == nil || got.TotalZqkBytes != 1024 {
		t.Fatalf("LoadStewardHealthSummary mismatch: got=%+v err=%v", got, err)
	}
	if writeErr := fileutil.WriteFile(StewardHealthSummaryPath(root), []byte("{invalid-json"), paths.FilePerm600); writeErr != nil {
		t.Fatalf("write corrupt summary: %v", writeErr)
	}
	if _, err := LoadStewardHealthSummary(root); err == nil {
		t.Fatalf("expected error on corrupt summary json")
	}

	if freed := truncateFileToTailBudget(filepath.Join(root, "absent.log"), 100, false); freed != 0 {
		t.Fatalf("expected 0 freed for absent file, got %d", freed)
	}
	smallLog := filepath.Join(root, "small.log")
	writeResourceFile(t, smallLog, []byte("line1\nline2\nline3\nline4\n"), 0)
	if freed := truncateFileToTailBudget(smallLog, 10, true); freed == 0 {
		t.Fatalf("expected non-zero dryRun freed bytes")
	}
	if freed := truncateFileToTailBudget(smallLog, 1, false); freed == 0 {
		t.Fatalf("expected non-zero live freed bytes with maxBytes=1")
	}
	if !canEvictForBudget(paths.CacheDir, "any", "f.bin") || !canEvictForBudget(paths.LogsDir, "rotate_and_prune", "app-2026-01-01-1.log") || canEvictForBudget(paths.LogsDir, "rotate_and_prune", "app.log") {
		t.Fatalf("canEvictForBudget returned unexpected result")
	}

	if n, b, err := enforceLogsTotalBudgetFallback("", 100, false, nil, nil); err != nil || n != 0 || b != 0 {
		t.Fatalf("expected no-op for empty logsDir, got %d %d %v", n, b, err)
	}
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	activeLog := filepath.Join(logsDir, "active.log")
	writeResourceFile(t, activeLog, []byte(strings.Repeat("log-entry-line\n", 20)), 0)
	writeResourceFile(t, filepath.Join(logsDir, "issues.json"), []byte(strings.Repeat(`{"a":1}`, 30)), 0)
	if err := fileutil.Symlink(activeLog, filepath.Join(logsDir, "link.log")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if n, b, err := enforceLogsTotalBudgetFallback(logsDir, 250, true, nil, map[string]int64{activeLog: 300}); err != nil || n == 0 || b == 0 {
		t.Fatalf("expected fallback dryRun reclaim, got files=%d bytes=%d err=%v", n, b, err)
	}
	if sz, changed, err := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "absent.log", size: 10}, 5, false); err != nil || changed || sz != 0 {
		t.Fatalf("expected absent file 0,false,nil, got %d %v %v", sz, changed, err)
	}
	if sz, changed, err := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "active.log", size: 300}, 99999, false); err != nil || changed || sz == 0 {
		t.Fatalf("expected target>=len no-op, got %d %v %v", sz, changed, err)
	}
}

func TestRootArtifacts_SymlinkSubdirTrackedAndSweep(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	realFile := filepath.Join(root, "real-target.txt")
	writeResourceFile(t, realFile, []byte("keep"), 0)
	if err := fileutil.Symlink(realFile, filepath.Join(root, "zqk-link")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "zqk-dir.out"), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	recentArtifact := filepath.Join(root, "zqk-recent.out")
	writeResourceFile(t, recentArtifact, []byte("recent"), 0)
	oldArtifact := filepath.Join(root, "zqk-old.out")
	writeResourceFile(t, oldArtifact, []byte("old"), 48*time.Hour)

	report, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{
		DryRun: false,
		MinAge: 1 * time.Hour,
	})
	if err != nil || report.RemovedCount != 1 {
		t.Fatalf("CleanRootBuildArtifacts unexpected: report=%+v err=%v", report, err)
	}
	if _, statErr := fileutil.Stat(recentArtifact); statErr != nil {
		t.Fatalf("expected recentArtifact skipped: %v", statErr)
	}
	if _, statErr := fileutil.Stat(oldArtifact); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected oldArtifact removed, err=%v", statErr)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if !strings.Contains(string(raw), "too_recent") {
		t.Fatalf("expected skip reason too_recent in report: %s", string(raw))
	}
}

func TestStreamCompaction_TieBreakersAndProportionalEdgeCases(t *testing.T) {
	t.Parallel()

	streamsDir := filepath.Join(t.TempDir(), paths.ProjectDataDir, paths.StreamsDir)
	now := time.Now().UTC()
	line := `{"k":"v","pad":"01234567890123456789"}` + "\n"
	seg1 := filepath.Join(streamsDir, "base_metric", "t1.jsonl")
	seg2 := filepath.Join(streamsDir, "base_metric", "t2.jsonl")
	seg3 := filepath.Join(streamsDir, "command_metric", "t3.jsonl")
	writeResourceFile(t, seg1, []byte(strings.Repeat(line, 3)), 2*time.Hour)
	writeResourceFile(t, seg2, []byte(strings.Repeat(line, 3)), 2*time.Hour)
	writeResourceFile(t, seg3, []byte(strings.Repeat(line, 3)), 1*time.Hour)

	state := &metricStreamCompactionState{
		res:          &StreamCompactionResult{},
		totalBytes:   int64(len(line) * 9),
		compactedSet: make(map[string]bool),
		dryRun:       false,
	}
	// Trigger proportional skip (cand.size <= 0 and cand.size <= target) then residual tie-breakers + target < 0 clamp.
	cands := []metricStreamCandidate{
		{path: filepath.Join(streamsDir, "base_metric", "empty.jsonl"), size: 0},
		{path: seg2, kind: "base_metric", size: int64(len(line) * 3), modTime: now.Add(-2 * time.Hour)},
		{path: seg1, kind: "base_metric", size: int64(len(line) * 3), modTime: now.Add(-2 * time.Hour)},
		{path: seg3, kind: "command_metric", size: int64(len(line) * 3), modTime: now.Add(-1 * time.Hour)},
	}
	if err := state.compactRemainingProportionally(cands, int64(len(line)*3), int64(len(line)*3)); err != nil {
		t.Fatalf("compactRemainingProportionally failed: %v", err)
	}
	state.totalBytes = int64(len(line) * 10)
	if err := state.compactResidualLargestFirst(cands, int64(len(line)*2)); err != nil {
		t.Fatalf("compactResidualLargestFirst tie-breakers failed: %v", err)
	}
	// Break early when already within effectiveMax.
	state.totalBytes = 10
	if err := state.compactResidualLargestFirst(cands, 100); err != nil {
		t.Fatalf("compactResidualLargestFirst early break failed: %v", err)
	}
}

func TestStreamChainTipsGC_FailClosedAndFileBudgetsWalk(t *testing.T) {
	t.Parallel()

	zqkDir := filepath.Join(t.TempDir(), paths.ProjectDataDir)
	tipsDir := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir)
	// Nested 3-part path -> false.
	deepTip := filepath.Join(tipsDir, "base_metric", "sub", "seg.jsonl.tip")
	writeResourceFile(t, deepTip, []byte("{}"), 0)
	if isOrphanedStreamChainTip(zqkDir, deepTip) {
		t.Fatalf("expected 3-part tip path to fail closed")
	}
	// Directory named .tip -> non-regular -> false, and unlink skips non-regular.
	dirTip := filepath.Join(tipsDir, "base_metric", "dir_seg.jsonl.tip")
	if err := fileutil.MkdirAll(dirTip, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll dirTip: %v", err)
	}
	if isOrphanedStreamChainTip(zqkDir, dirTip) {
		t.Fatalf("expected directory .tip to fail closed")
	}
	unlinkStreamChainTipSidecar(filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "dir_seg.jsonl"))

	// streams/<kind> is a regular file instead of directory -> isRealDirOrAbsent returns false.
	fileAsKindDir := filepath.Join(zqkDir, paths.StreamsDir, "command_metric")
	writeResourceFile(t, fileAsKindDir, []byte("not-a-dir"), 0)
	badKindTip := filepath.Join(tipsDir, "command_metric", "seg.jsonl.tip")
	writeResourceFile(t, badKindTip, []byte("{}"), 0)
	if isOrphanedStreamChainTip(zqkDir, badKindTip) {
		t.Fatalf("expected non-dir stream kind path to fail closed")
	}

	// FileBudgetWalk: fresh temp file preserved, aged stream file unlinks tip sidecar, cache evicts oldest, logs fallback live.
	freshTemp := filepath.Join(zqkDir, paths.CacheDir, ".tmp-fresh")
	writeResourceFile(t, freshTemp, []byte("fresh"), 0)
	oldCache1 := filepath.Join(zqkDir, paths.CacheDir, "a.bin")
	oldCache2 := filepath.Join(zqkDir, paths.CacheDir, "b.bin")
	writeResourceFile(t, oldCache1, []byte(strings.Repeat("a", 120)), 2*time.Hour)
	writeResourceFile(t, oldCache2, []byte(strings.Repeat("b", 120)), 1*time.Hour)

	agedSeg := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "aged_seg.jsonl")
	agedTip := filepath.Join(tipsDir, "base_metric", "aged_seg.jsonl.tip")
	writeResourceFile(t, agedSeg, []byte(`{"x":1}`+"\n"), 48*time.Hour)
	writeResourceFile(t, agedTip, []byte(`{"tip":"1"}`), 0)

	liveLog := filepath.Join(zqkDir, paths.LogsDir, "live.log")
	writeResourceFile(t, liveLog, []byte(strings.Repeat("entry-line-padding\n", 30)), 0)

	policies := []FileBudgetPolicy{
		{Directory: paths.CacheDir, MaxBytes: 150, Policy: "evict_oldest"},
		{Directory: paths.StreamsDir, MaxBytes: 1024, MaxAge: 24 * time.Hour, Policy: PolicyCompactMetricStreams},
		{Directory: paths.LogsDir, MaxBytes: 150, Policy: "rotate_and_prune"},
	}
	summary, err := SweepFileBudgets(filepath.Dir(zqkDir), policies, false)
	if err != nil {
		t.Fatalf("SweepFileBudgets failed: %v", err)
	}
	if summary.TotalFilesReclaimed < 2 {
		t.Fatalf("expected reclaimed files across cache/streams/logs, got %+v", summary)
	}
	if _, statErr := fileutil.Stat(agedTip); !fileutil.IsNotExist(statErr) {
		t.Fatalf("expected aged stream tip sidecar unlinked, err=%v", statErr)
	}
}

func TestLogsFallback_DanglingSymlinkSkipAndLiveTruncate(t *testing.T) {
	t.Parallel()

	logsDir := filepath.Join(t.TempDir(), paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Dangling symlink -> ignored cleanly during collectLogsFallbackCandidates.
	if err := fileutil.Symlink(filepath.Join(logsDir, "nonexistent.log"), filepath.Join(logsDir, "dangling.log")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	skipLog := filepath.Join(logsDir, "skip.log")
	liveLog := filepath.Join(logsDir, "keep.log")
	jsonSnap := filepath.Join(logsDir, "diag.json")
	writeResourceFile(t, skipLog, []byte(strings.Repeat("skip\n", 20)), 0)
	writeResourceFile(t, liveLog, []byte(strings.Repeat("keep-line-0123456789\n", 20)), 0)
	writeResourceFile(t, jsonSnap, []byte(`{"diag":true}`), 0)

	reclaimedFiles, reclaimedBytes, err := enforceLogsTotalBudgetFallback(
		logsDir,
		100,
		false,
		map[string]bool{skipLog: true},
		nil,
	)
	if err != nil || reclaimedFiles == 0 || reclaimedBytes == 0 {
		t.Fatalf("expected live fallback truncation, got files=%d bytes=%d err=%v", reclaimedFiles, reclaimedBytes, err)
	}
	if sz, changed, err := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "../escape.log", size: 10}, 5, false); err != nil || changed || sz != 10 {
		t.Fatalf("expected unsafe relSlash rejected cleanly, got %d %v %v", sz, changed, err)
	}
	if sz, changed, err := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "dangling.log", size: 10}, 5, false); err != nil || changed {
		t.Fatalf("expected symlink skipped cleanly, got %d %v %v", sz, changed, err)
	}
}

func TestReaper_EdgeCasesAndRootArtifactTracked(t *testing.T) {
	t.Parallel()

	root, zqkDir := newTempZQKRoot(t)

	// Local non-foreign daemon lock is preserved; non-lock file is ignored.
	localDaemonLock := filepath.Join(zqkDir, paths.StateDir, "daemon_locks", "local.lock")
	writeResourceFile(t, localDaemonLock, []byte("pid: 1\nproject_root: "+root+"\n"), 48*time.Hour)
	nonLock := filepath.Join(zqkDir, "locks", "not_a_lock.txt")
	writeResourceFile(t, nonLock, []byte("hi"), 48*time.Hour)

	// Single-line oversized log cannot be line-split; truncateLogForRetention keeps it untouched.
	singleLineLog := filepath.Join(zqkDir, paths.LogsDir, "single.log")
	writeResourceFile(t, singleLineLog, []byte(strings.Repeat("x", 600)), 0)

	// Compactable 4.2MB metric stream triggers ExecuteHygiene compaction path.
	bigStream := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "big_stream.json")
	line := `{"m":1,"pad":"012345678901234567890123456789012345678901234567890123456789"}` + "\n"
	repeats := (4*1024*1024 + 128*1024) / len(line)
	writeResourceFile(t, bigStream, []byte(strings.Repeat(line, repeats)), 0)

	// Root artifact dryRun + tracked skip.
	writeResourceFile(t, filepath.Join(root, "zqk-dry.out"), []byte("dry"), 48*time.Hour)
	if dryRep, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{DryRun: true, MinAge: time.Hour}); err != nil || dryRep.MatchedCount != 1 {
		t.Fatalf("expected DryRun MatchedCount=1, got %+v err=%v", dryRep, err)
	}
	writeResourceFile(t, filepath.Join(root, "zqk-tracked.out"), []byte("tracked"), 48*time.Hour)
	entries, err := fileutil.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	rep := &RootBuildArtifactReport{}
	for _, entry := range entries {
		if entry.Name() == "zqk-tracked.out" {
			if procErr := processRootArtifactEntry(root, entry.Name(), entry, map[string]bool{"zqk-tracked.out": true}, RootBuildArtifactOptions{}, time.Now(), rep); procErr != nil {
				t.Fatalf("processRootArtifactEntry tracked failed: %v", procErr)
			}
		}
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Reason != RootArtifactSkipGitTracked {
		t.Fatalf("expected git_tracked skip, got %+v", rep.Skipped)
	}

	report, err := ExecuteHygiene(root, HygieneOptions{
		ReapLocks:          true,
		EnforceRetention:   true,
		ReapMetrics:        true,
		SweepRootArtifacts: true,
		DryRun:             false,
		LockThreshold:      time.Hour,
		LogMaxAge:          24 * time.Hour,
		LogMaxSize:         100,
		MetricsMaxAge:      24 * time.Hour,
		RootArtifactMinAge: time.Hour,
	})
	if err != nil {
		t.Fatalf("ExecuteHygiene failed: %v", err)
	}
	if report.MetricsReaped == 0 {
		t.Fatalf("expected compacted metric stream in ExecuteHygiene, got %+v", report)
	}
	if _, statErr := fileutil.Stat(localDaemonLock); statErr != nil {
		t.Fatalf("expected local daemon lock preserved: %v", statErr)
	}
}

func TestReaper_ErrorBranchesEvictionAndPermissionBoundaries(t *testing.T) {
	t.Parallel()

	root, zqkDir := newTempZQKRoot(t)

	// Unreadable lock file hits OpenFile error in inspectAndReapStaleLockEntry & isLockUnheldOrDead.
	unreadableLock := filepath.Join(zqkDir, "locks", "unreadable.lock")
	writeResourceFile(t, unreadableLock, []byte(""), 48*time.Hour)
	chmodWithRestore(t, unreadableLock, 0o000, paths.FilePerm600)

	// Read-only oversized log hits writeErr in truncateLogForRetention.
	roLog := filepath.Join(zqkDir, paths.LogsDir, "readonly.log")
	writeResourceFile(t, roLog, []byte(strings.Repeat("line-padding-0123456789\n", 20)), 0)
	chmodWithRestore(t, roLog, 0o400, paths.FilePerm600)

	// Unreadable scorecards directory hits error append in ExecuteHygiene.
	scorecardsDir := filepath.Join(zqkDir, "scorecards")
	if err := fileutil.MkdirAll(scorecardsDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll scorecards: %v", err)
	}
	chmodWithRestore(t, scorecardsDir, 0o000, paths.DirPerm750)

	// Unreadable .git metadata hits applyRootArtifactSweep error path.
	gitMeta := filepath.Join(root, ".git")
	writeResourceFile(t, gitMeta, []byte("gitdir: /nonexistent"), 0)

	// Two metric segments totaling >32MB triggers EvictedPaths in ExecuteHygiene.
	line := `{"m":1,"pad":"01234567890123456789012345678901234567890123456789012345678901234567890123456789"}` + "\n"
	chunk := strings.Repeat(line, (17*1024*1024)/len(line))
	segOld := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "old_17mb.jsonl")
	segNew := filepath.Join(zqkDir, paths.StreamsDir, "base_metric", "new_17mb.jsonl")
	writeResourceFile(t, segOld, []byte(chunk), 2*time.Hour)
	writeResourceFile(t, segNew, []byte(chunk), 1*time.Hour)

	report, err := ExecuteHygiene(root, HygieneOptions{
		ReapLocks:          true,
		EnforceRetention:   true,
		ReapScorecards:     true,
		ReapMetrics:        true,
		SweepRootArtifacts: true,
		DryRun:             false,
		LockThreshold:      time.Hour,
		LogMaxAge:          24 * time.Hour,
		LogMaxSize:         100,
		MetricsMaxAge:      24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("ExecuteHygiene failed: %v", err)
	}
	if len(report.Errors) == 0 {
		t.Fatalf("expected recorded errors for unreadable scorecards/.git")
	}
	if report.MetricsReaped == 0 {
		t.Fatalf("expected evicted/compacted metric streams in ExecuteHygiene, got %+v", report)
	}

	// Verify InspectIOResources tolerates unreadable lock without panicking.
	if _, inspErr := InspectIOResources(context.Background(), root); inspErr != nil {
		t.Fatalf("InspectIOResources failed: %v", inspErr)
	}
}

type errDirEntry struct {
	name string
	err  error
}

func (e errDirEntry) Name() string                     { return e.name }
func (e errDirEntry) IsDir() bool                      { return false }
func (e errDirEntry) Type() fileutil.FileMode          { return 0 }
func (e errDirEntry) Info() (fileutil.FileInfo, error) { return nil, e.err }

func TestReaper_ScorecardsMetricsAndDirEntryErrors(t *testing.T) {
	t.Parallel()

	if cnt, b, r, err := ReapOrphanedScorecards("", false); err != nil || cnt != 0 || b != 0 || r != nil {
		t.Fatalf("expected empty root scorecards no-op, got %d %d %v %v", cnt, b, r, err)
	}
	if cnt, b, r, err := ReapAgedMetrics("", 0, false); err != nil || cnt != 0 || b != 0 || r != nil {
		t.Fatalf("expected empty root metrics no-op, got %d %d %v %v", cnt, b, r, err)
	}

	if _, ok := statDirEntryBestEffort(errDirEntry{name: "x", err: errors.New("stat fail")}); ok {
		t.Fatalf("expected statDirEntryBestEffort to return false on error")
	}

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)

	// Non-empty directory triggers non-IsNotExist error branch in removeFileBestEffort.
	nonEmpty := filepath.Join(root, "nonempty-dir")
	writeResourceFile(t, filepath.Join(nonEmpty, "child.txt"), []byte("x"), 0)
	removeFileBestEffort(nonEmpty)

	// Scorecards: subdir, non-json, and valid file_path fallback preserved.
	scDir := filepath.Join(zqkDir, "scorecards")
	if err := fileutil.MkdirAll(filepath.Join(scDir, "sub"), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll sc sub: %v", err)
	}
	writeResourceFile(t, filepath.Join(scDir, "ignore.txt"), []byte("skip"), 0)
	realSrc := filepath.Join(root, "pkg_real.go")
	writeResourceFile(t, realSrc, []byte("package x"), 0)
	writeResourceFile(t, filepath.Join(scDir, "encoded__name.json"), []byte(`{"file_path":"pkg_real.go"}`), 0)
	if cnt, _, _, err := ReapOrphanedScorecards(root, false); err != nil || cnt != 0 {
		t.Fatalf("expected existing file_path scorecard preserved, got cnt=%d err=%v", cnt, err)
	}

	// Metrics: subdir, non-metric ext, and aged .chunk reaped with default maxAge.
	cmDir := filepath.Join(zqkDir, paths.MetricsDir, paths.MetricsCommandMetricsSubdir)
	if err := fileutil.MkdirAll(filepath.Join(cmDir, "sub"), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll cm sub: %v", err)
	}
	writeResourceFile(t, filepath.Join(cmDir, "note.txt"), []byte("ignore"), 400*time.Hour)
	agedChunk := filepath.Join(cmDir, "old.chunk")
	writeResourceFile(t, agedChunk, []byte("chunk"), 400*time.Hour)
	if cnt, _, _, err := ReapAgedMetrics(root, 0, false); err != nil || cnt != 1 {
		t.Fatalf("expected 1 aged metric chunk reaped, got cnt=%d err=%v", cnt, err)
	}

	// Unreadable subdir in logs hits WalkDir error callback in EnforceLogRetention & SweepFileBudgets.
	badLogSub := filepath.Join(zqkDir, paths.LogsDir, "unreadable_sub")
	if err := fileutil.MkdirAll(badLogSub, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll badLogSub: %v", err)
	}
	chmodWithRestore(t, badLogSub, 0o000, paths.DirPerm750)
	if _, _, _, err := EnforceLogRetention(root, 0, 0, true); err != nil {
		t.Fatalf("EnforceLogRetention unexpected error: %v", err)
	}
	// Trigger logs fallback error path in enforceDirectoryBudget.
	writeResourceFile(t, filepath.Join(zqkDir, paths.LogsDir, "fill.log"), []byte(strings.Repeat("a\n", 100)), 0)
	if _, err := SweepFileBudgets(root, []FileBudgetPolicy{{Directory: paths.LogsDir, MaxBytes: 10, Policy: "rotate_and_prune"}}, true); err == nil {
		t.Log("SweepFileBudgets completed without error on unreadable log subdir")
	}

	// Hit processBudgetWalkEntry & collectMetricStreamCandidates WalkDir error branches.
	var walkSt dirBudgetWalkState
	if err := processBudgetWalkEntry(&walkSt, "p", errDirEntry{name: "e", err: errors.New("dir entry err")}, errors.New("walk err")); err != nil {
		t.Fatalf("processBudgetWalkEntry walk err: %v", err)
	}
	if err := processBudgetWalkEntry(&walkSt, "p", errDirEntry{name: "e", err: errors.New("info err")}, nil); err != nil {
		t.Fatalf("processBudgetWalkEntry info err: %v", err)
	}
	if _, _, err := collectMetricStreamCandidates(filepath.Join(zqkDir, paths.LogsDir), nil); err != nil {
		t.Fatalf("collectMetricStreamCandidates tolerated unreadable subdir: %v", err)
	}
}

func TestResourceHygiene_RootValidationStewardTelemetryAndTwoPassFallback(t *testing.T) {
	t.Parallel()

	if _, err := CleanRootBuildArtifacts(t.TempDir(), RootBuildArtifactOptions{MinAge: -time.Second}); err == nil {
		t.Fatalf("expected error on negative MinAge")
	}
	if _, err := CleanRootBuildArtifacts("", RootBuildArtifactOptions{}); err == nil {
		t.Fatalf("expected error on empty root")
	}
	if _, err := CleanRootBuildArtifacts("relative/root", RootBuildArtifactOptions{}); err == nil {
		t.Fatalf("expected error on relative root")
	}
	fileAsRoot := filepath.Join(t.TempDir(), "not_a_dir")
	writeResourceFile(t, fileAsRoot, []byte("x"), 0)
	if _, err := CleanRootBuildArtifacts(fileAsRoot, RootBuildArtifactOptions{}); err == nil {
		t.Fatalf("expected error when root is regular file")
	}

	// Missing entry during processRootArtifactEntry returns nil cleanly.
	rep := &RootBuildArtifactReport{}
	if err := processRootArtifactEntry(t.TempDir(), "zqk-vanished.out", errDirEntry{name: "zqk-vanished.out"}, nil, RootBuildArtifactOptions{}, time.Now(), rep); err != nil {
		t.Fatalf("expected vanished root artifact to return nil, got %v", err)
	}

	// Telemetry with persisted StewardHealth + cancelled ctx hits snapshot error + health load branches.
	root := t.TempDir()
	if err := PersistStewardHealthSummary(root, &StewardHealthSummary{TotalZqkFiles: 7, TotalZqkBytes: 42}); err != nil {
		t.Fatalf("PersistStewardHealthSummary: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	tel, err := InspectIOResources(cancelCtx, root)
	if err != nil || tel.StewardHealth == nil || tel.StewardHealth.TotalZqkFiles != 7 {
		t.Fatalf("expected StewardHealth loaded in telemetry, got %+v err=%v", tel, err)
	}

	// Two-pass logs fallback: 2 logs where fairShare keeps total > maxBytes after pass 1.
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	writeResourceFile(t, filepath.Join(logsDir, "a.log"), []byte(strings.Repeat("01234567890123456789\n", 10)), 0)
	writeResourceFile(t, filepath.Join(logsDir, "b.log"), []byte(strings.Repeat("01234567890123456789\n", 10)), 0)
	if n, b, err := enforceLogsTotalBudgetFallback(logsDir, 150, false, nil, nil); err != nil || n == 0 || b == 0 {
		t.Fatalf("expected two-pass fallback reclaim, got n=%d b=%d err=%v", n, b, err)
	}
}

func TestReapOrphanedProcesses_HooksAndClampRlimit(t *testing.T) {
	if got := clampRlimitToInt(^uint64(0)); got <= 0 {
		t.Fatalf("expected positive clamped rlimit, got %d", got)
	}
	if cnt, procs, err := ReapOrphanedProcesses("", false); err != nil || cnt != 0 || procs != nil {
		t.Fatalf("expected empty root no-op, got %d %v %v", cnt, procs, err)
	}

	root := t.TempDir()
	origList := listProcessesHook
	origActive := activeDaemonPIDsHook
	origCmd := getCommandLineHook
	t.Cleanup(func() {
		listProcessesHook = origList
		activeDaemonPIDsHook = origActive
		getCommandLineHook = origCmd
	})

	activeDaemonPIDsHook = func(string) (map[string]int, error) {
		return nil, errors.New("daemon probe fail")
	}
	listProcessesHook = func() ([]procEntry, error) {
		return nil, errors.New("ps fail")
	}
	if _, _, err := ReapOrphanedProcesses(root, true); err == nil {
		t.Fatalf("expected error when listProcessesHook fails")
	}
	// InspectIOResources tolerates ReapOrphanedProcesses error.
	if _, err := InspectIOResources(context.Background(), root); err != nil {
		t.Fatalf("InspectIOResources failed: %v", err)
	}

	// Simulate orphaned zqk process in dryRun mode -> hits InspectIOResources OrphanedProcesses non-empty branch too.
	listProcessesHook = func() ([]procEntry, error) {
		return []procEntry{{pid: 888888, ppid: 1, exe: "/usr/local/bin/zqk"}}, nil
	}
	getCommandLineHook = func(int) (string, error) {
		return "zqk daemon --project-root " + root, nil
	}
	tel, err := InspectIOResources(context.Background(), root)
	if err != nil || tel.OrphanedProcessCount != 1 || len(tel.OrphanedProcesses) != 1 {
		t.Fatalf("expected 1 orphaned process in telemetry, got %+v err=%v", tel, err)
	}

	// Real wake lease removal via removeWakeLeaseBestEffort.
	leasePath := filepath.Join(root, paths.ProjectDataDir, "agent-runtime", "wake_leases", "777777.json")
	writeResourceFile(t, leasePath, []byte(`{"pid":777777}`), 0)
	removeWakeLeaseBestEffort(root, 777777)
}

func TestStreamCompaction_ReadOnlyDirErrorsAndRecordNoOp(t *testing.T) {
	t.Parallel()

	st := &metricStreamCompactionState{res: &StreamCompactionResult{}, compactedSet: make(map[string]bool)}
	st.recordCompaction("/tmp/a.jsonl", 0)
	if st.res.FilesCompacted != 0 {
		t.Fatalf("expected 0 compacted on zero freed")
	}

	root := t.TempDir()
	streamsDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir)
	kindDir := filepath.Join(streamsDir, "base_metric")
	line := `{"m":1,"pad":"01234567890123456789"}` + "\n"
	seg1 := filepath.Join(kindDir, "seg1.jsonl")
	seg2 := filepath.Join(kindDir, "seg2.jsonl")
	writeResourceFile(t, seg1, []byte(strings.Repeat(line, 4)), 2*time.Hour)
	writeResourceFile(t, seg2, []byte(strings.Repeat(line, 4)), 1*time.Hour)

	chmodWithRestore(t, kindDir, 0o500, paths.DirPerm750)

	if _, err := compactMetricStreams(streamsDir, 100, 0, false, nil); err == nil {
		t.Fatalf("expected error evicting from read-only stream dir")
	}
	if _, err := compactMetricStreams(streamsDir, 10000, 40, false, nil); err == nil {
		t.Fatalf("expected error compacting in read-only stream dir")
	}
	if _, err := SweepFileBudgets(root, []FileBudgetPolicy{{Directory: paths.StreamsDir, MaxBytes: 100, Policy: PolicyCompactMetricStreams}}, false); err != nil {
		t.Fatalf("SweepFileBudgets tolerated compaction error: %v", err)
	}
}
