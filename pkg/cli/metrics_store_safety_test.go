package cli

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMetricsStore_NilGuardsAndDateTraversalBlocked(t *testing.T) {
	var nilStore *FileMetricsStore
	if got := nilStore.WindowDate(); got != "" {
		t.Fatalf("nil WindowDate = %q, want empty", got)
	}
	if err := nilStore.Load(); err == nil {
		t.Fatal("nil Load expected error")
	}
	if err := nilStore.Save(); err == nil {
		t.Fatal("nil Save expected error")
	}
	if err := nilStore.RollDay("2026-12-06"); err == nil {
		t.Fatal("nil RollDay expected error")
	}
	if err := nilStore.PruneOldChunks(); err == nil {
		t.Fatal("nil PruneOldChunks expected error")
	}
	if err := nilStore.RecordCommandExecution(&CommandMetric{Command: "x"}); err == nil {
		t.Fatal("nil store RecordCommandExecution expected error")
	}

	// cloneCommandMetricsMap skips nil entries safely
	cloned := cloneCommandMetricsMap(map[string]*CommandMetrics{
		"nil":   nil,
		"valid": {Command: "valid", InvocationCount: 2},
	})
	if len(cloned) != 1 || cloned["valid"] == nil {
		t.Fatalf("unexpected cloned map: %+v", cloned)
	}

	dir := t.TempDir()
	store, err := NewFileMetricsStore(filepath.Join(dir, "metrics.json"))
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}
	if err := store.RecordCommandExecution(nil); err == nil {
		t.Fatal("RecordCommandExecution(nil) expected error")
	}
	if err := store.RecordCommandExecution(&CommandMetric{
		Command:       "object list",
		NormalizedCmd: "object list",
		Duration:      10 * time.Millisecond,
		Timestamp:     time.Now().UTC(),
		Success:       true,
	}); err != nil {
		t.Fatalf("RecordCommandExecution(valid): %v", err)
	}

	// Traversal dateStr must be rejected in RollDay / archiveRolledMetrics
	for _, badDate := range []string{"../../evil", "2026/01/01", `2026\01`, "2026\x0001"} {
		if err := store.RollDay(badDate); err == nil {
			t.Errorf("RollDay(%q) expected traversal error, got nil", badDate)
		}
	}
}
