package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileMetricsStore_AtomicWriteLeavesNoTempArtifacts(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")

	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}

	// Run concurrent Record + Save calls to ensure unique temp files do not collide or leak.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test_metrics_atomic_save", "concurrent command_metrics atomic save test").StartSimple(func() {
			defer wg.Done()
			_ = store.RecordCommandExecution(&CommandMetric{
				Command:       "zqk",
				NormalizedCmd: "zqk system check",
				Duration:      time.Duration(idx+1) * time.Millisecond,
				Timestamp:     time.Now().UTC(),
				Success:       true,
			})
			_ = store.Save()
		})
	}
	wg.Wait()
	store.WaitForFlushes()

	if err := store.Save(); err != nil {
		t.Fatalf("final Save failed: %v", err)
	}

	// Verify command_metrics.json is valid JSON.
	data, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("read command_metrics.json: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("command_metrics.json invalid JSON: %v", err)
	}

	// Verify zero .tmp artifacts remain in the metrics directory.
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("unexpected temp artifact left behind: %s", entry.Name())
		}
	}
}

func TestWriteFileAtomic_CleansTempFileOnRenameError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Create a directory at the target path so Rename(file, dir) fails reliably.
	blockingDir := filepath.Join(dir, "command_metrics.json")
	if err := fileutil.MkdirAll(blockingDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blocking dir: %v", err)
	}

	err := fileutil.WriteFileAtomic(blockingDir, []byte(`{"metrics":{}}`), paths.FilePerm644)
	if err == nil {
		t.Fatal("expected error when renaming temp file over existing directory")
	}

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("temp file leaked after rename error: %s", entry.Name())
		}
	}
}

func TestTimeoutHook_WaitFlushesCommandMetricsWithNoTempArtifacts(t *testing.T) {
	t.Parallel()

	projectDir := t.TempDir()
	metricsDir := filepath.Join(projectDir, paths.ProjectDataDir, paths.MetricsDir)
	metricsPath := filepath.Join(metricsDir, paths.CommandMetricsFile)

	var prevLastSeen time.Time
	for i := 1; i <= 3; i++ {
		store, err := NewFileMetricsStore(metricsPath)
		if err != nil {
			t.Fatalf("run %d: NewFileMetricsStore: %v", i, err)
		}
		hook := NewTimeoutHook()
		hook.SetMetricsStore(store)

		if !prevLastSeen.IsZero() {
			for !time.Now().UTC().After(prevLastSeen) {
				runtime.Gosched()
			}
		}

		err = hook.WrapCommand(context.Background(), "zqk", []string{"object", "count", "backlog_item"}, func(execCtx context.Context) error {
			return nil
		})
		if err != nil {
			t.Fatalf("run %d: WrapCommand failed: %v", i, err)
		}
		hook.Wait()

		reloaded, err := NewFileMetricsStore(metricsPath)
		if err != nil {
			t.Fatalf("run %d: reload NewFileMetricsStore: %v", i, err)
		}
		allMetrics, err := reloaded.GetAllMetrics()
		if err != nil {
			t.Fatalf("run %d: GetAllMetrics: %v", i, err)
		}

		var totalInvocations int
		var latestLastSeen time.Time
		for _, m := range allMetrics {
			totalInvocations += m.InvocationCount
			if m.LastSeen.After(latestLastSeen) {
				latestLastSeen = m.LastSeen
			}
		}
		if latestLastSeen.IsZero() {
			t.Fatalf("run %d: expected non-zero last_seen timestamp", i)
		}
		if !prevLastSeen.IsZero() && !latestLastSeen.After(prevLastSeen) {
			t.Fatalf("run %d: expected last_seen %v to advance past %v", i, latestLastSeen, prevLastSeen)
		}
		prevLastSeen = latestLastSeen

		if totalInvocations != i {
			t.Fatalf("run %d: expected total invocation_count=%d, got %d (metrics=%+v)", i, i, totalInvocations, allMetrics)
		}

		entries, err := fileutil.ReadDir(metricsDir)
		if err != nil {
			t.Fatalf("run %d: ReadDir(%s): %v", i, metricsDir, err)
		}
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".tmp") {
				t.Fatalf("run %d: unexpected temp artifact left behind: %s", i, entry.Name())
			}
		}
	}

	// Verify explicit Save compacts deltas into valid command_metrics.json with zero .tmp leaks.
	finalStore, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("final NewFileMetricsStore: %v", err)
	}
	if err := finalStore.Save(); err != nil {
		t.Fatalf("final Save: %v", err)
	}
	data, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("read compacted %s: %v", metricsPath, err)
	}
	var payload struct {
		Metrics map[string]*CommandMetrics `json:"metrics"`
		Updated time.Time                  `json:"updated"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("invalid JSON in compacted command_metrics.json: %v", err)
	}
	if payload.Updated.IsZero() {
		t.Fatal("expected non-zero updated timestamp in compacted command_metrics.json")
	}
	var compactedInvocations int
	for _, m := range payload.Metrics {
		compactedInvocations += m.InvocationCount
	}
	if compactedInvocations != 3 {
		t.Fatalf("compacted total invocation_count=%d, want 3", compactedInvocations)
	}
}
