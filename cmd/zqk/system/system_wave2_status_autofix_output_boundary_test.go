package system

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storageaudit "github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemStatusHelpers_ParseHealthActivityAndResolveBinary(t *testing.T) {
	root := t.TempDir()
	if _, err := getProjectRoot(cli.ContextForProjectRoot(root)); err != nil {
		t.Fatalf("getProjectRoot: %v", err)
	}
	if name := getProjectName(root); name != filepath.Base(root) {
		t.Fatalf("getProjectName default = %q", name)
	}
	if st, detail := determineProjectStatus(root); st != projectStatusIncomplete || detail == "" {
		t.Fatalf("expected incomplete status, got (%q, %q)", st, detail)
	}
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(root), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	if st, detail := determineProjectStatus(root); st != projectStatusInitialized || detail == "" {
		t.Fatalf("expected initialized status, got (%q, %q)", st, detail)
	}

	// resolveStatusCheckBinary finds local bin/zqk when present
	localBin := paths.RepoBinPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(localBin), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bin dir: %v", err)
	}
	if err := fileutil.WriteFile(localBin, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatalf("write local bin: %v", err)
	}
	if got := resolveStatusCheckBinary(root); got != localBin {
		t.Fatalf("resolveStatusCheckBinary = %q, want %q", got, localBin)
	}

	// parseSystemCheckHealthOutput across invalid, ok, warning, critical
	hd := map[string]any{}
	if parseSystemCheckHealthOutput([]byte("no json"), hd, root) {
		t.Fatal("expected false for no json")
	}
	if parseSystemCheckHealthOutput([]byte("}backwards{"), hd, root) {
		t.Fatal("expected false for inverted braces")
	}
	if parseSystemCheckHealthOutput([]byte("{bad json}"), hd, root) {
		t.Fatal("expected false for invalid json")
	}
	if !parseSystemCheckHealthOutput([]byte(`prefix {"summary":{"blocking_issues":2,"warnings":1,"total_objects":5}} suffix`), hd, root) || hd[objects.FieldKeyStatus] != "critical" {
		t.Fatalf("expected critical health, got %v", hd)
	}
	hdWarn := map[string]any{}
	if !parseSystemCheckHealthOutput([]byte(`{"summary":{"blocking_issues":0,"warnings":3}}`), hdWarn, root) || hdWarn[objects.FieldKeyStatus] != "warning" {
		t.Fatalf("expected warning health, got %v", hdWarn)
	}
	hdOK := map[string]any{}
	if !parseSystemCheckHealthOutput([]byte(`{"summary":{"blocking_issues":0,"warnings":0}}`), hdOK, root) || hdOK[objects.FieldKeyStatus] != "partial_ok" {
		t.Fatalf("expected partial_ok health, got %v", hdOK)
	}

	// getRecentActivity with >5 entries and AppleDouble filtering + getSystemHealthDataMCPFast
	auditDir := storageaudit.MonthlyDir(root, time.Now().UTC())
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir audit dir: %v", err)
	}
	for _, fn := range []string{"._skip.yaml", "a1.yaml", "a2.yaml", "a3.yaml", "a4.yaml", "a5.yaml", "a6.yaml"} {
		if err := fileutil.WriteFile(filepath.Join(auditDir, fn), []byte("id: A\n"), 0600); err != nil {
			t.Fatalf("write %s: %v", fn, err)
		}
	}
	if recent := getRecentActivity(root); len(recent) != 5 {
		t.Fatalf("expected 5 recent entries, got %v", recent)
	}
	if mcpHealth := getSystemHealthDataMCPFast(root); mcpHealth["mcp_fast"] != true {
		t.Fatalf("unexpected mcp fast health: %v", mcpHealth)
	}
}

func TestWave2SystemAutofixRedundantField_BatchHandlerAndOutputIDs(t *testing.T) {
	// chooseRedundantField across Rules 0..7
	cases := []struct {
		a, b, target, want string
	}{
		{"technical_spec_refs", "related_object_refs", "DEC-1", "technical_spec_refs"},
		{"related_object_refs", "technical_spec_ref", "DEC-1", "technical_spec_ref"},
		{"related_object_refs", "goal_refs", "GOAL-1", "related_object_refs"},
		{"goal_refs", "related_object_refs", "GOAL-1", "related_object_refs"},
		{"assignee_persona_ref", "persona_refs", "PER-1", "persona_refs"},
		{"persona_refs", "stakeholder_refs", "PER-1", "persona_refs"},
		{"milestone_ref", "milestone_refs", "MS-1", "milestone_ref"},
		{"milestone_refs", "milestone_ref", "MS-1", "milestone_ref"},
		{"requirement_ref", "requirement_refs", "R-1", "requirement_ref"},
		{"requirement_refs", "requirement_ref", "R-1", "requirement_ref"},
		{"workstream_ref", "workstream_refs", "W-1", "workstream_ref"},
		{"workstream_refs", "workstream_ref", "W-1", "workstream_ref"},
		{"goal_ref", "goal_refs", "G-1", "goal_ref"},
		{"goal_refs", "goal_ref", "G-1", "goal_ref"},
		{"epic_ref", "epic_refs", "E-1", "epic_ref"},
		{"epic_refs", "epic_ref", "E-1", "epic_ref"},
		{"criteria_refs", "evidence_refs", "CRIT-1", "evidence_refs"},
		{"criteria_refs", "evidence_refs", "EVI-1", "criteria_refs"},
		{"criteria_refs", "evidence_refs", "OTHER-1", "evidence_refs"},
		{"dependencies", "dependency_refs", "D-1", "dependencies"},
		{"decision_refs", "technical_spec_refs", "SPEC-1", "decision_refs"},
		{"blocked_by_refs", "dependency_refs", "D-1", "dependency_refs"},
	}
	for _, tc := range cases {
		if got := chooseRedundantField(tc.a, tc.b, tc.target); got != tc.want {
			t.Fatalf("chooseRedundantField(%q, %q, %q) = %q, want %q", tc.a, tc.b, tc.target, got, tc.want)
		}
	}

	// checkBoolFlag / checkStringFlag / checkIntFlag + resolveEffectiveAutoFix + outputResultsIDs
	if checkBoolFlag(nil, "x") || checkStringFlag(nil, "x") != "" || checkIntFlag(nil, "x") != 0 {
		t.Fatal("nil cmd flag helpers must return zero values")
	}
	cmd := &cobra.Command{Use: "check"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("auto-fix-scheduler", true, "")
	cmd.Flags().String("delimiter", "\\t", "")
	cmd.Flags().Int("layer", 2, "")
	if !checkBoolFlag(cmd, "auto-fix") || checkIntFlag(cmd, "layer") != 2 {
		t.Fatal("flag helpers failed")
	}
	manyIssues := make([]Issue, 12)
	for i := range manyIssues {
		manyIssues[i] = Issue{Category: "schema", AutoFixable: true, Tier: 2}
	}
	if resolveEffectiveAutoFix(cmd, []CheckResult{{ObjectID: "G-1", Issues: manyIssues}}) {
		t.Fatal("expected resolveEffectiveAutoFix=false when >=10 batchable issues")
	}
	if err := outputResultsIDs(cmd, []CheckResult{{ObjectID: "G-1"}, {ObjectID: "G-2"}}); err != nil || out.String() != "G-1\tG-2\n" {
		t.Fatalf("outputResultsIDs: err=%v out=%q", err, out.String())
	}
}

func TestWave2SystemAutofixBatchHandlerGuards(t *testing.T) {
	// handleAutoFixBatching (few issues err, zero fixable nil) + handleSynchronousAutoFix
	root := t.TempDir()
	cliCtx := cli.ContextForProjectRoot(root)
	bCmd := &cobra.Command{Use: "check"}
	bCmd.Flags().Bool("auto-fix-scheduler", false, "")
	if err := handleAutoFixBatching(cliCtx, bCmd, root, []CheckResult{{ObjectID: "G-1"}}); err == nil {
		t.Fatal("expected too few issues error when scheduler disabled")
	}
	if err := bCmd.Flags().Set("auto-fix-scheduler", "true"); err != nil {
		t.Fatalf("set auto-fix-scheduler: %v", err)
	}
	if err := handleAutoFixBatching(cliCtx, bCmd, root, nil); err != nil {
		t.Fatalf("empty results batching should return nil: %v", err)
	}
	if got := handleSynchronousAutoFix(cliCtx, bCmd, root, []CheckResult{{ObjectID: "G-1"}}); len(got) != 1 {
		t.Fatalf("handleSynchronousAutoFix len = %d", len(got))
	}
}
