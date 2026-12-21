package system

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/ambient"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func TestHolonStatusCommand_HumanOutput(t *testing.T) {
	var buf bytes.Buffer
	err := runHolonStatus(&buf, false)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "Middle-Brain Holon Vitality & Telemetry Dashboard") {
		t.Fatalf("expected dashboard banner in output, got: %s", out)
	}
	if !strings.Contains(out, "ambient-stream-hydrator") {
		t.Fatalf("expected hydrator holon in output, got: %s", out)
	}
	if !strings.Contains(out, "ambient-river-convergence") {
		t.Fatalf("expected river engine in output, got: %s", out)
	}
	if !strings.Contains(out, "SYSTEM VITALS") {
		t.Fatalf("expected SYSTEM VITALS table in output, got: %s", out)
	}
	if !strings.Contains(out, "MIDDLE-BRAIN HOLONS") {
		t.Fatalf("expected MIDDLE-BRAIN HOLONS table in output, got: %s", out)
	}
}

func TestHolonStatusCommand_JSONOutput(t *testing.T) {
	var buf bytes.Buffer
	err := runHolonStatus(&buf, true)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	var snap ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(buf.Bytes(), &snap); err != nil {
		t.Fatalf("failed to decode JSON output: %v", err)
	}

	if snap.ActiveHolonCount < 2 {
		t.Fatalf("expected at least 2 active holons, got %d", snap.ActiveHolonCount)
	}
	if snap.HealthStatus == "" {
		t.Fatal("expected non-empty health status")
	}
}

func TestNewHolonStatusCmd(t *testing.T) {
	cmd := NewHolonStatusCmd()
	if cmd.Use != "holon-status" {
		t.Fatalf("expected use 'holon-status', got %s", cmd.Use)
	}
	if cmd.Flags().Lookup("json") == nil {
		t.Fatal("expected 'json' flag on command")
	}
	if cmd.Flags().Lookup("format") == nil {
		t.Fatal("expected 'format' flag on command")
	}
}

// explicitCommandArgs replaces a nil argument slice with an empty one. A nil
// argument slice makes Cobra fall back to os.Args, which contains the test
// runner flags when the command runs inside a test binary.
func explicitCommandArgs(args []string) []string {
	if args == nil {
		return []string{}
	}
	return args
}

func executeHolonStatusSubCmd(args ...string) (*bytes.Buffer, error) {
	cmd := NewHolonStatusSubCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs(explicitCommandArgs(args))
	err := cmd.Execute()
	return &buf, err
}

// TestHolonStatus_TableDrivenOutputFormats satisfies CRIT-1793589814624126000-aa123817
// by verifying table-driven format flags across both human-readable tabular and structured JSON.
func TestHolonStatus_TableDrivenOutputFormats(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		expectJSON   bool
		expectSubstr string
	}{
		{
			name:         "default format is table",
			args:         []string{},
			expectJSON:   false,
			expectSubstr: "Middle-Brain Holon Vitality & Telemetry Dashboard",
		},
		{
			name:         "explicit format table",
			args:         []string{"--format", "table"},
			expectJSON:   false,
			expectSubstr: "SYSTEM VITALS",
		},
		{
			name:         "explicit format json",
			args:         []string{"--format", "json"},
			expectJSON:   true,
			expectSubstr: `"health_status"`,
		},
		{
			name:         "shorthand format json (-f json)",
			args:         []string{"-f", "json"},
			expectJSON:   true,
			expectSubstr: `"active_holon_count"`,
		},
		{
			name:         "boolean json flag (--json)",
			args:         []string{"--json"},
			expectJSON:   true,
			expectSubstr: `"timestamp"`,
		},
		{
			name:         "case-insensitive format flag (--format JSON)",
			args:         []string{"--format", "JSON"},
			expectJSON:   true,
			expectSubstr: `"stream_count"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := executeHolonStatusSubCmd(tc.args...)
			if err != nil {
				t.Fatalf("unexpected execute error: %v", err)
			}

			output := buf.String()
			if !strings.Contains(output, tc.expectSubstr) {
				t.Fatalf("expected output to contain %q, got:\n%s", tc.expectSubstr, output)
			}

			if tc.expectJSON {
				var snap ambient.MiddleBrainTelemetrySnapshot
				if err := json.Unmarshal(buf.Bytes(), &snap); err != nil {
					t.Fatalf("failed to decode JSON output: %v\nOutput: %s", err, output)
				}
				if snap.HealthStatus == "" {
					t.Fatalf("expected valid health status in JSON output")
				}
			}
		})
	}
}

type boundaryTestCase struct {
	name                string
	aggregator          *ambient.HolonTelemetryAggregator
	expectedHealth      string
	expectedWarningText string
	expectNoHolonsText  bool
}

func createTestHealthyProviders(t *testing.T, ctx context.Context) (*ambient.HolonLifecycleRegistry, *ambient.StreamHydrator, *ambient.RiverConvergenceEngine) {
	t.Helper()
	reg := ambient.NewHolonLifecycleRegistry()
	if err := reg.Register("test-worker", "Test worker holon"); err != nil {
		t.Fatalf("failed to register test worker: %v", err)
	}
	if err := reg.Transition("test-worker", ambient.HolonPhaseStarting); err != nil {
		t.Fatalf("failed to transition test worker to starting: %v", err)
	}
	if err := reg.Transition("test-worker", ambient.HolonPhaseRunning); err != nil {
		t.Fatalf("failed to transition test worker to running: %v", err)
	}

	hydrator := ambient.NewStreamHydrator(ambient.DefaultStreamCapacity, ambient.DefaultMinWeightFloor)

	engine, err := ambient.NewRiverConvergenceEngine(ctx, ambient.RiverConfig{
		RootVisionID:       "VIS-ROOT-TEST",
		RootVisionVector:   []float64{1.0, 0.0, 0.0},
		ConvergenceWindow:  ambient.DefaultConvergenceWindow,
		MinConsensusDrops:  1,
		AlignmentThreshold: 0.70,
	})
	if err != nil {
		t.Fatalf("failed to initialize river engine: %v", err)
	}
	return reg, hydrator, engine
}

func assertBoundaryRecoveryOutput(t *testing.T, tc boundaryTestCase) {
	t.Helper()
	t.Run(tc.name+"_tabular", func(t *testing.T) {
		var buf bytes.Buffer
		err := runHolonStatusWithAggregator(&buf, false, tc.aggregator)
		if err != nil {
			t.Fatalf("expected nil error on boundary recovery, got %v", err)
		}

		output := buf.String()
		if !strings.Contains(output, "Middle-Brain Holon Vitality & Telemetry Dashboard") {
			t.Fatalf("expected dashboard banner in output, got: %s", output)
		}
		if !strings.Contains(output, tc.expectedHealth) {
			t.Fatalf("expected health status %q in output, got:\n%s", tc.expectedHealth, output)
		}
		if tc.expectedWarningText != "" && !strings.Contains(output, tc.expectedWarningText) {
			t.Fatalf("expected warning %q in output, got:\n%s", tc.expectedWarningText, output)
		}
		if tc.expectNoHolonsText && !strings.Contains(output, "(no holons registered)") {
			t.Fatalf("expected '(no holons registered)' in output, got:\n%s", output)
		}
	})

	t.Run(tc.name+"_json", func(t *testing.T) {
		var buf bytes.Buffer
		err := runHolonStatusWithAggregator(&buf, true, tc.aggregator)
		if err != nil {
			t.Fatalf("expected nil error on boundary recovery json, got %v", err)
		}

		var snap ambient.MiddleBrainTelemetrySnapshot
		if err := json.Unmarshal(buf.Bytes(), &snap); err != nil {
			t.Fatalf("failed to decode JSON output: %v\nOutput: %s", err, buf.String())
		}
		if snap.HealthStatus != tc.expectedHealth {
			t.Fatalf("expected health %q in snapshot, got %q", tc.expectedHealth, snap.HealthStatus)
		}
		if tc.expectedWarningText != "" {
			found := false
			for _, w := range snap.Warnings {
				if strings.Contains(w, tc.expectedWarningText) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected warning containing %q in warnings %v", tc.expectedWarningText, snap.Warnings)
			}
		}
	})
}

// TestHolonStatus_BoundaryRecovery_NilAggregatorAndNilRegistry tests boundary resilience
// when aggregator or lifecycle registry is nil.
func TestHolonStatus_BoundaryRecovery_NilAggregatorAndNilRegistry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, healthyHydrator, healthyEngine := createTestHealthyProviders(t, ctx)
	defer healthyEngine.Close()

	tests := []boundaryTestCase{
		{
			name:                "nil aggregator receiver recovery",
			aggregator:          nil,
			expectedHealth:      ambient.TelemetryHealthQuiescent,
			expectedWarningText: "nil telemetry aggregator receiver",
			expectNoHolonsText:  true,
		},
		{
			name:                "all nil providers recovery",
			aggregator:          ambient.NewHolonTelemetryAggregator(nil, nil, nil),
			expectedHealth:      ambient.TelemetryHealthQuiescent,
			expectedWarningText: "holon registry not configured",
			expectNoHolonsText:  true,
		},
		{
			name:                "nil registry provider recovery",
			aggregator:          ambient.NewHolonTelemetryAggregator(nil, healthyHydrator, healthyEngine),
			expectedHealth:      ambient.TelemetryHealthQuiescent,
			expectedWarningText: "holon registry not configured",
			expectNoHolonsText:  true,
		},
	}

	for _, tc := range tests {
		assertBoundaryRecoveryOutput(t, tc)
	}
}

// TestHolonStatus_BoundaryRecovery_DegradedProviders tests boundary resilience
// when hydrator or river convergence engine are uninitialized.
func TestHolonStatus_BoundaryRecovery_DegradedProviders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	healthyReg, healthyHydrator, healthyEngine := createTestHealthyProviders(t, ctx)
	defer healthyEngine.Close()

	tests := []boundaryTestCase{
		{
			name:                "nil hydrator provider recovery",
			aggregator:          ambient.NewHolonTelemetryAggregator(healthyReg, nil, healthyEngine),
			expectedHealth:      ambient.TelemetryHealthDegraded,
			expectedWarningText: "stream hydrator not configured",
			expectNoHolonsText:  false,
		},
		{
			name:                "nil river engine provider recovery",
			aggregator:          ambient.NewHolonTelemetryAggregator(healthyReg, healthyHydrator, nil),
			expectedHealth:      ambient.TelemetryHealthDegraded,
			expectedWarningText: "river convergence engine not configured",
			expectNoHolonsText:  false,
		},
	}

	for _, tc := range tests {
		assertBoundaryRecoveryOutput(t, tc)
	}
}

// TestHolonStatus_BoundaryRecovery_EmptyProviders tests boundary resilience
// when providers are empty initialized structures.
func TestHolonStatus_BoundaryRecovery_EmptyProviders(t *testing.T) {
	emptyReg := ambient.NewHolonLifecycleRegistry()
	emptyHydrator := ambient.NewStreamHydrator(ambient.DefaultStreamCapacity, ambient.DefaultMinWeightFloor)

	tc := boundaryTestCase{
		name:                "empty initialized providers recovery",
		aggregator:          ambient.NewHolonTelemetryAggregator(emptyReg, emptyHydrator, nil),
		expectedHealth:      ambient.TelemetryHealthQuiescent,
		expectedWarningText: "river convergence engine not configured",
		expectNoHolonsText:  true,
	}

	assertBoundaryRecoveryOutput(t, tc)
}

// TestRenderHolonTelemetry_NilSnapshot tests that RenderHolonTelemetry handles a completely nil snapshot gracefully.
func TestRenderHolonTelemetry_NilSnapshot(t *testing.T) {
	var bufTable bytes.Buffer
	if err := RenderHolonTelemetry(&bufTable, nil, false); err != nil {
		t.Fatalf("expected nil error on nil snapshot tabular render, got: %v", err)
	}
	if !strings.Contains(bufTable.String(), "telemetry snapshot uninitialized") {
		t.Fatalf("expected fallback warning in tabular output, got: %s", bufTable.String())
	}

	var bufJSON bytes.Buffer
	if err := RenderHolonTelemetry(&bufJSON, nil, true); err != nil {
		t.Fatalf("expected nil error on nil snapshot json render, got: %v", err)
	}
	var snap ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(bufJSON.Bytes(), &snap); err != nil {
		t.Fatalf("failed to decode JSON from nil snapshot fallback: %v", err)
	}
	if snap.HealthStatus != ambient.TelemetryHealthQuiescent {
		t.Fatalf("expected quiescent health status, got: %s", snap.HealthStatus)
	}
}

// TestHolonCommands_HierarchyAndRegistration verifies the full command hierarchy
// `zqk system holon status`, `zqk system holon`, and `zqk system holon-status`.
func TestHolonCommands_HierarchyAndRegistration(t *testing.T) {
	parentCmd := NewHolonCmd()
	if parentCmd.Use != "holon" {
		t.Fatalf("expected use 'holon', got %s", parentCmd.Use)
	}

	statusSubCmd, _, err := parentCmd.Find([]string{"status"})
	if err != nil || statusSubCmd == nil {
		t.Fatalf("expected 'status' subcommand under 'holon', got err: %v", err)
	}
	if statusSubCmd.Use != "status" {
		t.Fatalf("expected subcommand use 'status', got %s", statusSubCmd.Use)
	}

	// Verify executing parent command directly
	var bufParent bytes.Buffer
	parentCmd.SetOut(&bufParent)
	parentCmd.SetArgs([]string{"--format", "json"})
	if err := parentCmd.Execute(); err != nil {
		t.Fatalf("failed to execute parent holon command: %v", err)
	}
	var snap ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(bufParent.Bytes(), &snap); err != nil {
		t.Fatalf("failed to decode json from parent command: %v", err)
	}

	// Verify executing status subcommand via parent
	var bufSub bytes.Buffer
	parentCmd.SetOut(&bufSub)
	parentCmd.SetArgs([]string{"status", "--format", "json"})
	if err := parentCmd.Execute(); err != nil {
		t.Fatalf("failed to execute status subcommand via parent: %v", err)
	}
	var snapSub ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(bufSub.Bytes(), &snapSub); err != nil {
		t.Fatalf("failed to decode json from status subcommand: %v", err)
	}

	// Verify standalone holon-status command
	statusCmd := NewHolonStatusCmd()
	var bufStatus bytes.Buffer
	statusCmd.SetOut(&bufStatus)
	statusCmd.SetArgs([]string{"--format", "json"})
	if err := statusCmd.Execute(); err != nil {
		t.Fatalf("failed to execute holon-status command: %v", err)
	}
	var snapStandalone ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(bufStatus.Bytes(), &snapStandalone); err != nil {
		t.Fatalf("failed to decode json from holon-status: %v", err)
	}
}

// TestNewSystemCmd_HolonRegistration verifies that NewSystemCmd registers both
// 'holon' and 'holon-status'.
func TestNewSystemCmd_HolonRegistration(t *testing.T) {
	sysCmd := NewSystemCmd()

	subCmd, _, err := sysCmd.Find([]string{"holon", "status"})
	if err != nil || subCmd == nil {
		t.Fatalf("expected to resolve 'system holon status', got err: %v", err)
	}

	compatCmd, _, err := sysCmd.Find([]string{"holon-status"})
	if err != nil || compatCmd == nil {
		t.Fatalf("expected to resolve 'system holon-status', got err: %v", err)
	}
}

// TestHolonStatus_OperationalProof_AmbientTelemetryReport satisfies REQ-1793619495851164000-2ffc306d
// and CRIT-1793619529893485000-ef59301b by verifying table and JSON rendering of AmbientTelemetryReport.
func TestHolonStatus_OperationalProof_AmbientTelemetryReport(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	report := ambient.NewAmbientTelemetryReport(
		ambient.WithTimestamp(now),
		ambient.WithStatus(ambient.TelemetryStatusHealthy),
		ambient.WithUptime(10*time.Second),
		ambient.WithActiveHolonsCount(4),
		ambient.WithCircuitBreakerStatus(ambient.CircuitBreakerStatusClosed),
		ambient.WithRunwayWatermark(12),
		ambient.WithMeshMetrics(ambient.HolonMeshMetrics{
			IngestRate:       120.5,
			ConvergenceScore: 100.0,
			DivergenceCount:  0,
			EventThroughput:  350.0,
			StreamLatencyMs:  1.2,
		}),
		ambient.WithComponent(ambient.ComponentHealth{
			Name:          "intent_stream",
			Status:        ambient.TelemetryStatusHealthy,
			LastHeartbeat: now,
		}),
	)

	// 1. Tabular output
	var bufTable bytes.Buffer
	if err := RenderAmbientTelemetryReport(&bufTable, report, false); err != nil {
		t.Fatalf("unexpected error rendering table: %v", err)
	}
	tableOut := bufTable.String()
	if !strings.Contains(tableOut, "AMBIENT RUNTIME TELEMETRY REPORT") {
		t.Fatalf("expected banner in table output, got: %s", tableOut)
	}
	if !strings.Contains(tableOut, "Active Holons:          4") {
		t.Fatalf("expected active holons count in table output, got: %s", tableOut)
	}
	if !strings.Contains(tableOut, "Runway Watermark:       12") {
		t.Fatalf("expected runway watermark in table output, got: %s", tableOut)
	}

	// 2. JSON output
	var bufJSON bytes.Buffer
	if err := RenderAmbientTelemetryReport(&bufJSON, report, true); err != nil {
		t.Fatalf("unexpected error rendering JSON: %v", err)
	}
	var decoded ambient.AmbientTelemetryReport
	if err := json.Unmarshal(bufJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("failed to decode JSON output: %v", err)
	}
	if decoded.ActiveHolonsCount != 4 {
		t.Fatalf("expected 4 active holons, got %d", decoded.ActiveHolonsCount)
	}
	if decoded.RunwayWatermark != 12 {
		t.Fatalf("expected runway watermark 12, got %d", decoded.RunwayWatermark)
	}
	if decoded.CircuitBreakerStatus != ambient.CircuitBreakerStatusClosed {
		t.Fatalf("expected circuit breaker closed, got %s", decoded.CircuitBreakerStatus)
	}

	// 3. Nil-safety on RenderAmbientTelemetryReport
	var bufNilTable bytes.Buffer
	if err := RenderAmbientTelemetryReport(&bufNilTable, nil, false); err != nil {
		t.Fatalf("unexpected error on nil table report: %v", err)
	}
	if !strings.Contains(bufNilTable.String(), "stopped") {
		t.Fatalf("expected stopped status on nil report, got: %s", bufNilTable.String())
	}

	var bufNilJSON bytes.Buffer
	if err := RenderAmbientTelemetryReport(&bufNilJSON, nil, true); err != nil {
		t.Fatalf("unexpected error on nil JSON report: %v", err)
	}
	var nilDecoded ambient.AmbientTelemetryReport
	if err := json.Unmarshal(bufNilJSON.Bytes(), &nilDecoded); err != nil {
		t.Fatalf("failed to decode nil JSON report: %v", err)
	}
	if nilDecoded.Status != ambient.TelemetryStatusStopped {
		t.Fatalf("expected stopped status for nil report, got %s", nilDecoded.Status)
	}
}

// TestHolonStatus_OperationalProof_RenderHolonTelemetryPayload verifies unified polymorphic rendering.
func TestHolonStatus_OperationalProof_RenderHolonTelemetryPayload(t *testing.T) {
	// 1. Payload with AmbientTelemetryReport
	report := ambient.NewAmbientTelemetryReport(
		ambient.WithStatus(ambient.TelemetryStatusHealthy),
		ambient.WithActiveHolonsCount(3),
	)
	var bufReport bytes.Buffer
	if err := RenderHolonTelemetryPayload(&bufReport, report, true); err != nil {
		t.Fatalf("failed to render report payload: %v", err)
	}
	var repDecoded ambient.AmbientTelemetryReport
	if err := json.Unmarshal(bufReport.Bytes(), &repDecoded); err != nil {
		t.Fatalf("failed to unmarshal report json: %v", err)
	}
	if repDecoded.ActiveHolonsCount != 3 {
		t.Fatalf("expected 3 active holons, got %d", repDecoded.ActiveHolonsCount)
	}

	// 2. Payload with MiddleBrainTelemetrySnapshot
	snapshot := &ambient.MiddleBrainTelemetrySnapshot{
		HealthStatus:     ambient.TelemetryHealthHealthy,
		ActiveHolonCount: 5,
	}
	var bufSnap bytes.Buffer
	if err := RenderHolonTelemetryPayload(&bufSnap, snapshot, true); err != nil {
		t.Fatalf("failed to render snapshot payload: %v", err)
	}
	var snapDecoded ambient.MiddleBrainTelemetrySnapshot
	if err := json.Unmarshal(bufSnap.Bytes(), &snapDecoded); err != nil {
		t.Fatalf("failed to unmarshal snapshot json: %v", err)
	}
	if snapDecoded.ActiveHolonCount != 5 {
		t.Fatalf("expected 5 active holons, got %d", snapDecoded.ActiveHolonCount)
	}
}

// TestHolonStatus_OperationalProof_EngineFlag verifies zqk system holon status --engine.
func TestHolonStatus_OperationalProof_EngineFlag(t *testing.T) {
	buf, err := executeHolonStatusSubCmd("--engine", "--format", "json")
	if err != nil {
		t.Fatalf("unexpected execute error: %v", err)
	}

	var report ambient.AmbientTelemetryReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("failed to decode engine telemetry report json: %v", err)
	}
	if report.ActiveHolonsCount != defaultRuntimeHolonCount {
		t.Fatalf("expected %d active holons, got %d", defaultRuntimeHolonCount, report.ActiveHolonsCount)
	}
	if report.CircuitBreakerStatus != ambient.CircuitBreakerStatusClosed {
		t.Fatalf("expected circuit breaker closed, got %s", report.CircuitBreakerStatus)
	}
}

func executeHolonStatusStandalone(args ...string) (*bytes.Buffer, error) {
	cmd := NewHolonStatusCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(explicitCommandArgs(args))
	return &buf, cmd.Execute()
}

// TestHolonStatus_YAMLParityAndUnsupportedFormat verifies -f yaml output parity
// across holon-status, holon status, --engine, nil-safety renderers, and fail-closed
// rejection of unsupported format values.
func TestHolonStatus_YAMLParityAndUnsupportedFormat(t *testing.T) {
	// 1. Standalone holon-status -f yaml
	bufStatus, err := executeHolonStatusStandalone("-f", "yaml")
	if err != nil {
		t.Fatalf("holon-status -f yaml failed: %v", err)
	}
	var snap map[string]any
	if err := yaml.Unmarshal(bufStatus.Bytes(), &snap); err != nil {
		t.Fatalf("failed to decode YAML from holon-status: %v\noutput:\n%s", err, bufStatus.String())
	}
	if _, ok := snap["healthstatus"]; !ok {
		if _, ok2 := snap["health_status"]; !ok2 {
			t.Fatalf("expected health status field in YAML output, got keys: %v", snap)
		}
	}

	// 2. Engine mode --engine -f yaml via holon status subcommand
	bufEngine, err := executeHolonStatusSubCmd("--engine", "-f", "yaml")
	if err != nil {
		t.Fatalf("holon status --engine -f yaml failed: %v", err)
	}
	var report map[string]any
	if err := yaml.Unmarshal(bufEngine.Bytes(), &report); err != nil {
		t.Fatalf("failed to decode YAML from engine mode: %v\noutput:\n%s", err, bufEngine.String())
	}
	if len(report) == 0 {
		t.Fatal("expected non-empty YAML engine telemetry report")
	}

	// 3. Nil-safety and payload dispatcher with yaml format
	var nilSnapBuf bytes.Buffer
	if err := RenderHolonTelemetryWithFormat(&nilSnapBuf, nil, holonFormatYAML); err != nil {
		t.Fatalf("RenderHolonTelemetryWithFormat(nil, yaml) failed: %v", err)
	}
	var nilRepBuf bytes.Buffer
	if err := RenderAmbientTelemetryReportWithFormat(&nilRepBuf, nil, holonFormatYAML); err != nil {
		t.Fatalf("RenderAmbientTelemetryReportWithFormat(nil, yaml) failed: %v", err)
	}
	var genericBuf bytes.Buffer
	if err := RenderHolonTelemetryPayloadWithFormat(&genericBuf, map[string]string{"status": "ok"}, holonFormatYAML); err != nil {
		t.Fatalf("RenderHolonTelemetryPayloadWithFormat(generic, yaml) failed: %v", err)
	}
	if !strings.Contains(genericBuf.String(), "status: ok") {
		t.Fatalf("expected YAML generic payload, got: %s", genericBuf.String())
	}

	// 4. Negative boundary: unsupported format must fail closed
	if _, err := executeHolonStatusStandalone("-f", "xml"); err == nil || !strings.Contains(err.Error(), "unsupported --format") {
		t.Fatalf("expected unsupported --format error for -f xml, got: %v", err)
	}
}

// TestHolonStatus_ASTAudit ensures that holon_status.go and holon_status_test.go
// have zero medium or high severity AST violations.
func TestHolonStatus_ASTAudit(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"holon_status.go", "holon_status_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("failed to audit %s: %v", file, err)
		}

		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}
