package resourcehygiene

import (
	"context"
	"path/filepath"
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
