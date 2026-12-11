package autopilot

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestAutopilot_StaticFloor_OptionSchemaAndValidation(t *testing.T) {
	cmd := NewAutopilotCmd()
	if cmd.Use != "autopilot" {
		t.Fatalf("expected Use 'autopilot', got %q", cmd.Use)
	}

	flags := []string{"intent", "plan-id", "model", "budget-tokens", "verify", "dry-run"}
	for _, f := range flags {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("missing expected flag: %s", f)
		}
	}
}

func TestAutopilot_NegativeAdversarialBoundary_EmptyIntentAndPlan(t *testing.T) {
	ctx := context.Background()
	sec := &pkgctx.SecurityContext{AccountID: "ACC-TEST"}
	tmpDir := t.TempDir()
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to init test storage: %v", err)
	}

	opts := AutopilotOptions{
		Intent:       "",
		PlanID:       "",
		BudgetTokens: 1000,
	}

	execErr := ExecuteAutopilot(ctx, sec, store, opts, nil)
	if execErr == nil {
		t.Fatal("expected error for empty intent and plan, got nil")
	}
}

func TestAutopilot_NegativeAdversarialBoundary_NonPositiveBudget(t *testing.T) {
	ctx := context.Background()
	sec := &pkgctx.SecurityContext{AccountID: "ACC-TEST"}
	tmpDir := t.TempDir()
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to init test storage: %v", err)
	}

	opts := AutopilotOptions{
		Intent:       "Build feature",
		BudgetTokens: 0,
	}

	execErr := ExecuteAutopilot(ctx, sec, store, opts, nil)
	if execErr == nil {
		t.Fatal("expected error for non-positive budget, got nil")
	}
}

func TestAutopilot_OperationalDynamicProof_ValidExecution(t *testing.T) {
	ctx := context.Background()
	sec := &pkgctx.SecurityContext{AccountID: "ACC-TEST"}
	tmpDir := t.TempDir()
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to init test storage: %v", err)
	}

	opts := AutopilotOptions{
		Intent:       "Scaffold feature XYZ",
		BudgetTokens: 50000,
		Verify:       true,
		DryRun:       true,
	}

	if err := ExecuteAutopilot(ctx, sec, store, opts, nil); err != nil {
		t.Fatalf("expected clean execution, got: %v", err)
	}
}

func TestAutopilot_DryRunPrintsExplicitSummaryInAllFormats(t *testing.T) {
	ctx := context.Background()
	sec := &pkgctx.SecurityContext{AccountID: "ACC-TEST"}
	tmpDir := t.TempDir()
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to init test storage: %v", err)
	}

	opts := AutopilotOptions{
		Intent:       "Add webhook notifications",
		BudgetTokens: 25000,
		Verify:       true,
		DryRun:       true,
	}

	var buf bytes.Buffer
	if err := ExecuteAutopilot(ctx, sec, store, opts, &buf); err != nil {
		t.Fatalf("ExecuteAutopilot dry-run failed: %v", err)
	}
	textOut := buf.String()
	if !strings.Contains(textOut, "Autopilot Dry-Run Summary") || !strings.Contains(textOut, "Add webhook notifications") {
		t.Fatalf("expected explicit dry-run text summary, got: %q", textOut)
	}

	summary, err := PlanAutopilot(ctx, sec, store, opts)
	if err != nil {
		t.Fatalf("PlanAutopilot failed: %v", err)
	}
	if !summary.DryRun || summary.Summary == "" || len(summary.PlannedSteps) == 0 {
		t.Fatalf("expected populated summary for json/yaml output, got: %+v", summary)
	}
	jsonBytes, err := json.Marshal(summary)
	if err != nil || !strings.Contains(string(jsonBytes), `"dry_run":true`) {
		t.Fatalf("expected valid JSON dry-run summary, err=%v out=%s", err, string(jsonBytes))
	}
}
