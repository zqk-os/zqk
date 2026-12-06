package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMergeCommandMetrics_FullAggregation(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	dst := map[string]*CommandMetrics{
		"object list": {
			InvocationCount: 2,
			SuccessCount:    1,
			FailureCount:    1,
			TimeoutCount:    0,
			FastestDuration: 50 * time.Millisecond,
			SlowestDuration: 150 * time.Millisecond,
			AvgDuration:     100 * time.Millisecond,
			MaxMemoryBytes:  1000,
			AvgMemoryBytes:  800,
			FirstSeen:       t1,
			LastSeen:        t1,
		},
	}

	src := map[string]*CommandMetrics{
		"object list": {
			InvocationCount: 2,
			SuccessCount:    1,
			FailureCount:    0,
			TimeoutCount:    1,
			FastestDuration: 20 * time.Millisecond,
			SlowestDuration: 300 * time.Millisecond,
			AvgDuration:     200 * time.Millisecond,
			MaxMemoryBytes:  2500,
			AvgMemoryBytes:  1200,
			FirstSeen:       t0,
			LastSeen:        t2,
		},
		"system doctor": {
			InvocationCount: 1,
			SuccessCount:    1,
			FastestDuration: 10 * time.Millisecond,
			SlowestDuration: 10 * time.Millisecond,
			AvgDuration:     10 * time.Millisecond,
			FirstSeen:       t2,
			LastSeen:        t2,
		},
	}

	mergeCommandMetrics(dst, src)

	got := dst["object list"]
	if got == nil {
		t.Fatal("expected merged entry for 'object list'")
	}
	if got.InvocationCount != 4 || got.SuccessCount != 2 || got.FailureCount != 1 || got.TimeoutCount != 1 {
		t.Fatalf("unexpected merged counts: %+v", got)
	}
	if got.FastestDuration != 20*time.Millisecond || got.SlowestDuration != 300*time.Millisecond {
		t.Fatalf("unexpected duration bounds: fastest=%v slowest=%v", got.FastestDuration, got.SlowestDuration)
	}
	if got.AvgDuration != 150*time.Millisecond || got.BaselineDuration != 150*time.Millisecond {
		t.Fatalf("unexpected avg/baseline duration: avg=%v baseline=%v", got.AvgDuration, got.BaselineDuration)
	}
	if got.ErrorRate != 25 || got.TimeoutRate != 25 {
		t.Fatalf("unexpected rates: error=%v timeout=%v", got.ErrorRate, got.TimeoutRate)
	}
	if got.MaxMemoryBytes != 2500 || got.AvgMemoryBytes != 1000 {
		t.Fatalf("unexpected memory stats: max=%d avg=%d", got.MaxMemoryBytes, got.AvgMemoryBytes)
	}
	if !got.FirstSeen.Equal(t0) || !got.LastSeen.Equal(t2) {
		t.Fatalf("unexpected timestamps: first=%v last=%v", got.FirstSeen, got.LastSeen)
	}

	if dst["system doctor"] == nil || dst["system doctor"].InvocationCount != 1 {
		t.Fatalf("expected new entry copied for 'system doctor', got %+v", dst["system doctor"])
	}
	// Mutating src after merge must not mutate copied dst entry.
	src["system doctor"].InvocationCount = 99
	if dst["system doctor"].InvocationCount != 1 {
		t.Fatal("expected deep copy of new command metrics entry")
	}
}

func TestLoadAliasesFromSpecs_ValidAndMissingDir(t *testing.T) {
	ar := NewAliasRegistry()
	if err := ar.LoadAliasesFromSpecs(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatal("expected error for missing specs dir")
	}

	specsDir := t.TempDir()
	specYAML := "id: CMD-OBJ-INSPECT\nkind: command_spec\ntitle: Object Inspect\ncommand_name: object inspectcustom\nname: object inspectcustom\ndescription: Inspect an object\n"
	if err := fileutil.WriteFile(filepath.Join(specsDir, "object_inspect_command.yaml"), []byte(specYAML), paths.FilePerm600); err != nil {
		t.Fatalf("write spec yaml: %v", err)
	}

	if err := ar.LoadAliasesFromSpecs(specsDir); err != nil {
		t.Fatalf("LoadAliasesFromSpecs failed: %v", err)
	}
	if resolved := ar.Resolve("inspectcustom"); len(resolved) == 0 || resolved[0] != "object inspectcustom" {
		t.Fatalf("expected alias 'inspectcustom' -> ['object inspectcustom'], got %v", resolved)
	}
}

func TestOutputBulkResult_FallbackAndTableEdges(t *testing.T) {
	// Unmarshalable payload triggers JSON fallback path.
	badPayload := map[string]any{"bad": make(chan int)}
	jsonFallback, err := OutputBulkResultJSON(badPayload, "update", 2, 1, 1)
	if err != nil {
		t.Fatalf("OutputBulkResultJSON returned unexpected error: %v", err)
	}
	if !strings.Contains(string(jsonFallback), "failed to marshal result") {
		t.Fatalf("expected JSON fallback error message, got %s", jsonFallback)
	}

	// Table output with empty-ID error and "get" operation results count.
	tbl, err := OutputBulkResultTable(
		2, 1, 1,
		[]map[string]any{{"id": "OBJ-1"}},
		[]BulkErrorInfo{{Index: 1, Message: "boom"}},
		"get",
	)
	if err != nil {
		t.Fatalf("OutputBulkResultTable returned error: %v", err)
	}
	s := string(tbl)
	if !strings.Contains(s, "Index 1: boom") || !strings.Contains(s, "Retrieved 1 object(s)") {
		t.Fatalf("unexpected table output:\n%s", s)
	}
}
