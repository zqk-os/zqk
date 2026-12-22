package resourcehygiene

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSweepFileBudgets_ReclaimsTmpLogsAndCacheAndPersistsHealthSummary(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, ".zqk")
	for _, sub := range []string{"logs", "metrics", "scheduler/state", "streams", "cache", "state"} {
		if err := fileutil.MkdirAll(filepath.Join(zqkDir, filepath.FromSlash(sub)), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}

	oldTime := time.Now().UTC().Add(-2 * time.Hour)

	// 1. Orphaned temp file in metrics alongside active command_metrics.json
	orphanTmp := filepath.Join(zqkDir, "metrics", "command_metrics.json.tmp")
	activeMetrics := filepath.Join(zqkDir, "metrics", "command_metrics.json")
	if err := fileutil.WriteFile(orphanTmp, []byte(strings.Repeat("t", 512)), paths.FilePerm644); err != nil {
		t.Fatalf("write orphan tmp: %v", err)
	}
	_ = fileutil.Chtimes(orphanTmp, oldTime, oldTime)
	if err := fileutil.WriteFile(activeMetrics, []byte(`{"metrics":{}}`), paths.FilePerm644); err != nil {
		t.Fatalf("write active metrics: %v", err)
	}

	// 2. Oversized human log exceeding per-file budget
	humanLog := filepath.Join(zqkDir, "logs", "log-events-human.log")
	var logBuilder strings.Builder
	for i := 0; i < 60; i++ {
		logBuilder.WriteString("[info] event line payload 0123456789abcdef\n")
	}
	if err := fileutil.WriteFile(humanLog, []byte(logBuilder.String()), paths.FilePerm600); err != nil {
		t.Fatalf("write human log: %v", err)
	}

	// 3. Cache files exceeding directory budget (oldest should be evicted)
	cacheOld := filepath.Join(zqkDir, "cache", "old.bin")
	cacheNew := filepath.Join(zqkDir, "cache", "new.bin")
	if err := fileutil.WriteFile(cacheOld, []byte(strings.Repeat("a", 600)), paths.FilePerm644); err != nil {
		t.Fatalf("write cacheOld: %v", err)
	}
	_ = fileutil.Chtimes(cacheOld, oldTime, oldTime)
	if err := fileutil.WriteFile(cacheNew, []byte(strings.Repeat("b", 400)), paths.FilePerm644); err != nil {
		t.Fatalf("write cacheNew: %v", err)
	}

	policies := []FileBudgetPolicy{
		{Directory: "logs", MaxBytes: 2048, MaxFileBytes: 512, MaxAge: 48 * time.Hour, Policy: "rotate_and_prune"},
		{Directory: "metrics", MaxBytes: 4096, MaxAge: 14 * 24 * time.Hour, Policy: "prune_chunks_and_tmp"},
		{Directory: "scheduler/state", MaxBytes: 4096, MaxAge: 7 * 24 * time.Hour, Policy: "prune_aged"},
		{Directory: "streams", MaxBytes: 4096, MaxAge: 14 * 24 * time.Hour, Policy: "prune_aged"},
		{Directory: "cache", MaxBytes: 500, MaxAge: 7 * 24 * time.Hour, Policy: "evict_oldest"},
		{Directory: "state", MaxBytes: 4096, MaxAge: 14 * 24 * time.Hour, Policy: "prune_tmp_and_aged"},
	}

	summary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: 30 * time.Minute,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("SweepFileBudgetsWithOptions: %v", err)
	}

	// Verify orphan tmp reaped and active command_metrics.json preserved
	if _, err := fileutil.Stat(orphanTmp); !fileutil.IsNotExist(err) {
		t.Fatalf("expected orphaned command_metrics.json.tmp to be removed")
	}
	if _, err := fileutil.Stat(activeMetrics); err != nil {
		t.Fatalf("expected active command_metrics.json to be preserved: %v", err)
	}
	if summary.TempFilesReaped != 1 {
		t.Fatalf("expected TempFilesReaped=1, got %d", summary.TempFilesReaped)
	}

	// Verify human log was truncated under budget
	logStat, err := fileutil.Stat(humanLog)
	if err != nil {
		t.Fatalf("stat humanLog: %v", err)
	}
	if logStat.Size() > 512 {
		t.Fatalf("expected humanLog <= 512 bytes after sweep, got %d", logStat.Size())
	}
	if summary.Directories["logs"].BytesReclaimed <= 0 {
		t.Fatalf("expected positive bytes reclaimed for logs")
	}

	// Verify oldest cache entry evicted while newest kept
	if _, err := fileutil.Stat(cacheOld); !fileutil.IsNotExist(err) {
		t.Fatalf("expected oldest cache file to be evicted")
	}
	if _, err := fileutil.Stat(cacheNew); err != nil {
		t.Fatalf("expected newest cache file to be kept: %v", err)
	}
	if summary.Directories["cache"].OverBudget {
		t.Fatalf("expected cache directory to be within budget after eviction")
	}

	if summary.TotalBytesReclaimed <= 0 || summary.TotalFilesReclaimed < 3 {
		t.Fatalf("expected aggregate reclaim metrics, got files=%d bytes=%d", summary.TotalFilesReclaimed, summary.TotalBytesReclaimed)
	}
	if summary.TotalZqkBytes <= 0 || summary.TotalZqkFiles <= 0 {
		t.Fatalf("expected positive total .zqk footprint, got files=%d bytes=%d", summary.TotalZqkFiles, summary.TotalZqkBytes)
	}

	// Persist and verify atomic write + Load + InspectIOResources integration
	if err := PersistStewardHealthSummary(root, summary); err != nil {
		t.Fatalf("PersistStewardHealthSummary: %v", err)
	}
	loaded, err := LoadStewardHealthSummary(root)
	if err != nil || loaded == nil {
		t.Fatalf("LoadStewardHealthSummary failed: loaded=%v err=%v", loaded, err)
	}
	if loaded.TotalBytesReclaimed != summary.TotalBytesReclaimed {
		t.Fatalf("reloaded TotalBytesReclaimed mismatch: got %d want %d", loaded.TotalBytesReclaimed, summary.TotalBytesReclaimed)
	}

	ioTel, err := InspectIOResources(context.Background(), root)
	if err != nil {
		t.Fatalf("InspectIOResources: %v", err)
	}
	if ioTel.StewardHealth == nil {
		t.Fatalf("expected InspectIOResources to surface persisted StewardHealth")
	}
	if ioTel.StewardHealth.TotalBytesReclaimed != summary.TotalBytesReclaimed {
		t.Fatalf("InspectIOResources StewardHealth mismatch: got %d want %d", ioTel.StewardHealth.TotalBytesReclaimed, summary.TotalBytesReclaimed)
	}
}

func writeTimedFixture(t *testing.T, path string, data []byte, modTime time.Time) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := fileutil.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestSweepFileBudgets_OrphanStreamChainTips(t *testing.T) {
	t.Parallel()

	t.Run("operational_reaps_orphans_and_dry_run_parity", testOrphanStreamChainTipsOperational)
	t.Run("operational_metric_eviction_and_age_prune_unlink_sidecars", testStreamEvictionUnlinksTipSidecars)
	t.Run("negative_preserves_live_tips_grace_window_and_untrusted_paths", testOrphanStreamChainTipsNegativeBoundaries)
	t.Run("negative_helper_fail_closed_boundaries", testOrphanStreamChainTipHelperFailClosed)
}

func testOrphanStreamChainTipsOperational(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	tipsRoot := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir)
	oldTime := time.Now().UTC().Add(-2 * time.Hour)

	orphans := []string{
		filepath.Join(tipsRoot, "audit_event", "2026-12-01_pid101_stream.json.tip"),
		filepath.Join(tipsRoot, "change_journal_entry", "2026-12-01_pid102_stream.json.tip"),
		filepath.Join(tipsRoot, "base_metric", "2026-12-01_pid103_stream.json.tip"),
	}
	payload := []byte(`{"count":4,"last_hash":"` + strings.Repeat("a", 64) + `"}`)
	for _, p := range orphans {
		writeTimedFixture(t, p, payload, oldTime)
	}

	// Budget is smaller than the 3 orphan .tip files so .zqk/state starts over budget.
	expectedBytes := int64(len(orphans) * len(payload))
	policies := []FileBudgetPolicy{{
		Directory: paths.StateDir,
		MaxBytes:  int64(len(payload)),
		MaxAge:    14 * 24 * time.Hour,
		Policy:    "prune_tmp_and_aged",
	}}

	drySummary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: 30 * time.Minute,
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("dry-run SweepFileBudgetsWithOptions: %v", err)
	}
	dryTel := drySummary.Directories[paths.StateDir]
	if dryTel.FilesReclaimed != len(orphans) || dryTel.BytesReclaimed != expectedBytes {
		t.Fatalf("dry-run reclaim mismatch: got files=%d bytes=%d, want files=%d bytes=%d",
			dryTel.FilesReclaimed, dryTel.BytesReclaimed, len(orphans), expectedBytes)
	}
	if dryTel.OverBudget {
		t.Fatalf("expected dry-run projected state dir within budget, got %+v", dryTel)
	}
	for _, p := range orphans {
		if !fileutil.Exists(p) {
			t.Fatalf("dry-run must not delete %s", p)
		}
	}

	liveSummary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: 30 * time.Minute,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("live SweepFileBudgetsWithOptions: %v", err)
	}
	liveTel := liveSummary.Directories[paths.StateDir]
	if liveTel.FilesReclaimed != len(orphans) || liveTel.BytesReclaimed != expectedBytes {
		t.Fatalf("live reclaim mismatch: got files=%d bytes=%d, want files=%d bytes=%d",
			liveTel.FilesReclaimed, liveTel.BytesReclaimed, len(orphans), expectedBytes)
	}
	if liveTel.OverBudget || len(liveSummary.OverBudgetDirs) != 0 {
		t.Fatalf("expected state dir within budget after orphan tip GC, got tel=%+v over=%v",
			liveTel, liveSummary.OverBudgetDirs)
	}
	for _, p := range orphans {
		if fileutil.Exists(p) {
			t.Fatalf("expected orphaned tip %s to be deleted", p)
		}
	}

	// Second sweep must be an idempotent no-op.
	secondSummary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: 30 * time.Minute,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("second SweepFileBudgetsWithOptions: %v", err)
	}
	if secondTel := secondSummary.Directories[paths.StateDir]; secondTel.FilesReclaimed != 0 || secondTel.BytesReclaimed != 0 {
		t.Fatalf("expected idempotent no-op on second sweep, got %+v", secondTel)
	}
}

func testStreamEvictionUnlinksTipSidecars(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	streamsDir := filepath.Join(zqkDir, paths.StreamsDir)
	tipsRoot := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir)

	now := time.Now().UTC()
	oldMetricSeg := filepath.Join(streamsDir, "base_metric", "2026-12-10_pid10_stream.json")
	newMetricSeg := filepath.Join(streamsDir, "base_metric", "2026-12-12_pid20_stream.json")
	agedCustomSeg := filepath.Join(streamsDir, "ephemeral_stream", "2020-01-01_stream.json")

	oldMetricTip := filepath.Join(tipsRoot, "base_metric", "2026-12-10_pid10_stream.json.tip")
	newMetricTip := filepath.Join(tipsRoot, "base_metric", "2026-12-12_pid20_stream.json.tip")
	agedCustomTip := filepath.Join(tipsRoot, "ephemeral_stream", "2020-01-01_stream.json.tip")

	writeTimedFixture(t, oldMetricSeg, buildMetricJSONL("base_metric", 1, 20), now.Add(-48*time.Hour))
	writeTimedFixture(t, newMetricSeg, buildMetricJSONL("base_metric", 21, 5), now.Add(-1*time.Hour))
	writeTimedFixture(t, agedCustomSeg, []byte(`{"id":"EP-1"}`+"\n"), now.Add(-30*24*time.Hour))

	tipBody := []byte(`{"count":5,"last_hash":"` + strings.Repeat("b", 64) + `"}`)
	writeTimedFixture(t, oldMetricTip, tipBody, now)
	writeTimedFixture(t, newMetricTip, tipBody, now)
	writeTimedFixture(t, agedCustomTip, tipBody, now)

	policies := []FileBudgetPolicy{
		{
			Directory:    paths.StreamsDir,
			MaxBytes:     1024,
			MaxFileBytes: 4096,
			MaxAge:       14 * 24 * time.Hour,
			Policy:       PolicyCompactMetricStreams,
		},
		{
			Directory: paths.StateDir,
			MaxBytes:  4096,
			MaxAge:    14 * 24 * time.Hour,
			Policy:    "prune_tmp_and_aged",
		},
	}

	if _, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: 30 * time.Minute,
		DryRun:        false,
	}); err != nil {
		t.Fatalf("SweepFileBudgetsWithOptions: %v", err)
	}

	if fileutil.Exists(oldMetricSeg) || fileutil.Exists(oldMetricTip) {
		t.Fatalf("expected evicted metric segment and sidecar tip to be removed (seg=%v tip=%v)",
			fileutil.Exists(oldMetricSeg), fileutil.Exists(oldMetricTip))
	}
	if fileutil.Exists(agedCustomSeg) || fileutil.Exists(agedCustomTip) {
		t.Fatalf("expected age-pruned stream segment and sidecar tip to be removed (seg=%v tip=%v)",
			fileutil.Exists(agedCustomSeg), fileutil.Exists(agedCustomTip))
	}
	if !fileutil.Exists(newMetricSeg) || !fileutil.Exists(newMetricTip) {
		t.Fatalf("expected active metric segment and sidecar tip to be preserved (seg=%v tip=%v)",
			fileutil.Exists(newMetricSeg), fileutil.Exists(newMetricTip))
	}
}

func testOrphanStreamChainTipsNegativeBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	streamsDir := filepath.Join(zqkDir, paths.StreamsDir)
	tipsRoot := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir)

	now := time.Now().UTC()
	ancientTime := now.Add(-30 * 24 * time.Hour)
	freshTime := now.Add(-5 * time.Minute)
	tipBody := []byte(`{"count":2,"last_hash":"` + strings.Repeat("c", 64) + `"}`)

	// 1. Live .tip sidecars whose backing segments exist MUST survive even when ancient and over budget.
	preserved := make([]string, 0, 12)
	for _, kind := range []string{"audit_event", "change_journal_entry", "base_metric"} {
		segName := "2026-11-01_pid10_stream.json"
		writeTimedFixture(t, filepath.Join(streamsDir, kind, segName), []byte(`{"id":"LIVE-1"}`+"\n"), ancientTime)
		liveTip := filepath.Join(tipsRoot, kind, segName+".tip")
		writeTimedFixture(t, liveTip, tipBody, ancientTime)
		preserved = append(preserved, liveTip)
	}

	// 2. Fresh orphaned .tip inside TempOrphanAge grace window MUST survive.
	freshOrphan := filepath.Join(tipsRoot, "audit_event", "2026-12-22_pid99_stream.json.tip")
	writeTimedFixture(t, freshOrphan, tipBody, freshTime)
	preserved = append(preserved, freshOrphan)

	// 3. Non-.tip, top-level, deeply nested, and crafted path-traversal filenames MUST fail closed.
	untrusted := []string{
		filepath.Join(tipsRoot, "audit_event", "notes.json"),
		filepath.Join(tipsRoot, "top_level.tip"),
		filepath.Join(tipsRoot, "audit_event", "nested", "deep_stream.json.tip"),
		filepath.Join(tipsRoot, "audit_event", "...tip"),
		filepath.Join(tipsRoot, "audit_event", "..escape.tip"),
		filepath.Join(tipsRoot, "audit_event", "a..b.tip"),
	}
	for _, p := range untrusted {
		writeTimedFixture(t, p, tipBody, ancientTime)
		preserved = append(preserved, p)
	}

	// 4. Symlink .tip pointing outside .zqk MUST NOT be deleted and target MUST remain intact.
	outsideTarget := filepath.Join(root, "outside_secret.txt")
	writeTimedFixture(t, outsideTarget, []byte("keep-me"), ancientTime)
	symlinkTip := filepath.Join(tipsRoot, "audit_event", "2026-10-01_pid7_stream.json.tip")
	if err := os.Symlink(outsideTarget, symlinkTip); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	summary, err := SweepFileBudgetsWithOptions(root, FileBudgetSweepOptions{
		Policies: []FileBudgetPolicy{{
			Directory: paths.StateDir,
			MaxBytes:  32, // deliberately over budget
			MaxAge:    24 * time.Hour,
			Policy:    "prune_tmp_and_aged",
		}},
		TempOrphanAge: 30 * time.Minute,
		DryRun:        false,
	})
	if err != nil {
		t.Fatalf("SweepFileBudgetsWithOptions: %v", err)
	}
	tel := summary.Directories[paths.StateDir]
	if tel.FilesReclaimed != 0 || tel.BytesReclaimed != 0 {
		t.Fatalf("expected 0 files reclaimed for protected/untrusted tip fixtures, got %+v", tel)
	}
	for _, p := range preserved {
		if !fileutil.Exists(p) {
			t.Fatalf("protected/untrusted fixture must never be deleted: %s", p)
		}
	}
	if _, err := fileutil.Lstat(symlinkTip); err != nil {
		t.Fatalf("symlink tip must not be deleted: %v", err)
	}
	if !fileutil.Exists(outsideTarget) {
		t.Fatalf("symlink target outside .zqk must remain intact")
	}
}

func testOrphanStreamChainTipHelperFailClosed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	tipsRoot := filepath.Join(zqkDir, paths.StateDir, paths.StreamChainTipsSubdir)
	streamsDir := filepath.Join(zqkDir, paths.StreamsDir)

	if isUnderStreamChainTipsDir("", "/tmp/x") || isUnderStreamChainTipsDir(zqkDir, "") {
		t.Fatal("expected blank inputs to return false for isUnderStreamChainTipsDir")
	}
	if isOrphanedStreamChainTip("", "/tmp/x") || isOrphanedStreamChainTip(zqkDir, "") {
		t.Fatal("expected blank inputs to return false for isOrphanedStreamChainTip")
	}
	if isOrphanedStreamChainTip(zqkDir, filepath.Join(zqkDir, paths.StateDir, "other.tip")) {
		t.Fatal("expected path outside stream_chain_tips to fail closed")
	}

	// Non-directory file at .zqk/streams/broken_kind causes ENOTDIR -> must fail closed.
	brokenKindFile := filepath.Join(streamsDir, "broken_kind")
	writeTimedFixture(t, brokenKindFile, []byte("not-a-dir"), time.Now().UTC())
	brokenTip := filepath.Join(tipsRoot, "broken_kind", "2026-12-01_stream.json.tip")
	writeTimedFixture(t, brokenTip, []byte(`{"count":1}`), time.Now().UTC())
	if isOrphanedStreamChainTip(zqkDir, brokenTip) {
		t.Fatal("expected non-directory streams/<kind> to fail closed")
	}

	// Symlinked streams/<kind> directory -> must fail closed.
	realDir := filepath.Join(root, "real_target")
	if err := fileutil.MkdirAll(realDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir real_target: %v", err)
	}
	symKindDir := filepath.Join(streamsDir, "sym_kind")
	if err := os.Symlink(realDir, symKindDir); err != nil {
		t.Fatalf("symlink streams/sym_kind: %v", err)
	}
	symKindTip := filepath.Join(tipsRoot, "sym_kind", "2026-12-01_stream.json.tip")
	writeTimedFixture(t, symKindTip, []byte(`{"count":1}`), time.Now().UTC())
	if isOrphanedStreamChainTip(zqkDir, symKindTip) {
		t.Fatal("expected symlinked streams/<kind> dir to fail closed")
	}

	// Unreadable streams/<kind> directory (EACCES) -> must fail closed on non-root Unix.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		lockedKindDir := filepath.Join(streamsDir, "locked_kind")
		if err := fileutil.MkdirAll(lockedKindDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir locked_kind: %v", err)
		}
		if err := os.Chmod(lockedKindDir, 0o000); err != nil {
			t.Fatalf("chmod locked_kind: %v", err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(lockedKindDir, paths.DirPerm755); err != nil {
				t.Errorf("restore chmod locked_kind: %v", err)
			}
		})
		lockedTip := filepath.Join(tipsRoot, "locked_kind", "2026-12-01_stream.json.tip")
		writeTimedFixture(t, lockedTip, []byte(`{"count":1}`), time.Now().UTC())
		if isOrphanedStreamChainTip(zqkDir, lockedTip) {
			t.Fatal("expected permission error on backing segment stat to fail closed")
		}
	}

	// unlinkStreamChainTipSidecar must ignore non-stream paths and refuse symlinks.
	unlinkStreamChainTipSidecar("")
	unlinkStreamChainTipSidecar(filepath.Join(root, "not_streams", "kind", "seg.json"))
	symTarget := filepath.Join(root, "keep_sidecar_target.txt")
	writeTimedFixture(t, symTarget, []byte("keep"), time.Now().UTC())
	symSeg := filepath.Join(streamsDir, "base_metric", "2026-12-09_stream.json")
	symTip := filepath.Join(tipsRoot, "base_metric", "2026-12-09_stream.json.tip")
	if err := fileutil.MkdirAll(filepath.Dir(symTip), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir symTip dir: %v", err)
	}
	if err := os.Symlink(symTarget, symTip); err != nil {
		t.Fatalf("symlink symTip: %v", err)
	}
	unlinkStreamChainTipSidecar(symSeg)
	if _, err := fileutil.Lstat(symTip); err != nil {
		t.Fatalf("unlinkStreamChainTipSidecar must not delete symlink sidecar: %v", err)
	}
	if !fileutil.Exists(symTarget) {
		t.Fatal("unlinkStreamChainTipSidecar must not touch symlink target")
	}
}
