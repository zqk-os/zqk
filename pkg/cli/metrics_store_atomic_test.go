package cli

import (
	"encoding/json"
	"path/filepath"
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
