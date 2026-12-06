package ambient

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/ambient"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStatusOutputWrapper_MarshalJSONAndFormatTableEdges(t *testing.T) {
	payload := map[string]any{
		"component": "ambient",
		"status":    "running",
	}
	w := &statusOutputWrapper{
		payload: payload,
		running: true,
		pid:     0,
		report:  nil,
	}

	raw, err := w.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if decoded["component"] != "ambient" {
		t.Fatalf("expected component=ambient, got %v", decoded["component"])
	}

	// running=true, report=nil fallback line
	tbl, err := w.FormatTable()
	if err != nil {
		t.Fatalf("FormatTable (nil report) failed: %v", err)
	}
	if !strings.Contains(string(tbl), "Status:                 running\n") {
		t.Fatalf("unexpected fallback table: %q", string(tbl))
	}

	// running=true, report!=nil, pid=0 branch
	w.report = ambient.NewAmbientTelemetryReport(ambient.WithStatus(ambient.TelemetryStatusHealthy))
	tbl, err = w.FormatTable()
	if err != nil {
		t.Fatalf("FormatTable (pid=0) failed: %v", err)
	}
	if !strings.Contains(string(tbl), "Status:                 running\nHealth:") {
		t.Fatalf("expected running without PID, got %q", string(tbl))
	}
}

func TestApplyConvergenceMetrics_ValidAndInvalidJSON(t *testing.T) {
	projectRoot := t.TempDir()
	ambDir := filepath.Join(paths.StateDirPath(projectRoot), "ambient")
	if err := fileutil.MkdirAll(ambDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	metricsFile := filepath.Join(ambDir, "convergence_metrics.json")

	// Invalid JSON path should be ignored gracefully.
	if err := fileutil.WriteFile(metricsFile, []byte("{not-json"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile invalid failed: %v", err)
	}
	payload := map[string]any{}
	report := ambient.NewAmbientTelemetryReport(ambient.WithStatus(ambient.TelemetryStatusHealthy))
	applyConvergenceMetrics(projectRoot, payload, report)
	if _, ok := payload["convergence"]; ok {
		t.Fatal("expected invalid JSON not to populate convergence")
	}

	// Valid JSON path populates payload and report mesh metrics.
	validJSON := `{"divergence_count": 3, "convergence_score": 97.5}`
	if err := fileutil.WriteFile(metricsFile, []byte(validJSON), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile valid failed: %v", err)
	}
	applyConvergenceMetrics(projectRoot, payload, report)
	if _, ok := payload["convergence"]; !ok {
		t.Fatal("expected valid JSON to populate convergence")
	}
	if report.MeshMetrics.DivergenceCount != 3 {
		t.Fatalf("expected DivergenceCount=3, got %d", report.MeshMetrics.DivergenceCount)
	}
	if report.MeshMetrics.ConvergenceScore != 97.5 {
		t.Fatalf("expected ConvergenceScore=97.5, got %v", report.MeshMetrics.ConvergenceScore)
	}
}

func TestDaemonHelperEdgeGuards(t *testing.T) {
	if isForeignAmbientLock("") {
		t.Fatal("expected empty projectRoot not to be a foreign lock")
	}
	if isForeignAmbientLock("   ") {
		t.Fatal("expected whitespace projectRoot not to be a foreign lock")
	}
	if pids := findAmbientPIDsFromProcessTable(""); len(pids) != 0 {
		t.Fatalf("expected no pids for empty projectRoot, got %v", pids)
	}
	if pids := findAmbientPIDsFromProcessTable("   "); len(pids) != 0 {
		t.Fatalf("expected no pids for whitespace projectRoot, got %v", pids)
	}
}
