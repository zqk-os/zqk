// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cmdSystemWave6RegressionTestRel = "pkg/validation/qa/cmd_system_wave6_zero_qa_ast_regression_test.go"
const cmdSystemWave6OversizedFuncLines = 105

var cmdSystemWave6TargetRelPaths = []string{
	"cmd/zqk/system/auto_fix_batch_handler.go",
	"cmd/zqk/system/autofix_reactive_gate.go",
	"cmd/zqk/system/context_event.go",
	"cmd/zqk/system/dashboard.go",
	"cmd/zqk/system/federate.go",
	"cmd/zqk/system/init_impl.go",
	"cmd/zqk/system/metrics.go",
	"cmd/zqk/system/show_validation_progress_display.go",
	"cmd/zqk/system/snapshot_scenario_main_helpers.go",
	"cmd/zqk/system/upgrade.go",
	"cmd/zqk/system/verify_completion.go",
	"cmd/zqk/system/wave6_helpers.go",
}

// TestCmdSystemWave6ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 11 Plan 222 cmd/zqk/system Wave 6 hotspots, their wave6 helper, and this regression test.
func TestCmdSystemWave6ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), cmdSystemWave6TargetRelPaths...)
	auditTargets = append(auditTargets, cmdSystemWave6RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSystemWave6ZeroQAAST_OperationalDynamicProof dynamically audits all remediated
// cmd/zqk/system Wave 6 production files and validates a clean refactored fixture via ASTAuditor.
func TestCmdSystemWave6ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, cmdSystemWave6TargetRelPaths)

	cleanFixture := `package syswave6clean

type snapshotRunner interface {
	Begin() error
}

func runClean(r snapshotRunner, mode string) error {
	switch mode {
	case "dry":
		return nil
	case "live":
		return r.Begin()
	default:
		return r.Begin()
	}
}
`
	tmpFile := filepath.Join(t.TempDir(), "cmd_system_wave6_clean_fixture.go")
	if err := fileutil.WriteFile(tmpFile, []byte(cleanFixture), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile clean fixture failed: %v", err)
	}
	assertZeroBlockingASTFindingsForFile(t, auditor, tmpFile, "cmd_system_wave6_clean_fixture.go")
}

// TestCmdSystemWave6ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed across every anti-pattern class eliminated in Plan 222 cmd/zqk/system Wave 6.
func TestCmdSystemWave6ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "sys_wave6_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package syswave6neg\n\nfunc readFlag() (string, error) { return \"\", nil }\n\nfunc dropErr() {\n\t_, _ = readFlag()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "sys_wave6_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave6OversizedFuncLines),
		},
		{
			name:     "long conditional chain",
			fileName: "sys_wave6_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package syswave6neg\n\nfunc pickWindow(day string, allTime bool) string {\n\tif day != \"\" {\n\t\treturn day\n\t} else if allTime {\n\t\treturn \"all\"\n\t} else {\n\t\treturn \"recent\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "sys_wave6_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package syswave6neg\n\nfunc isComplete(obj map[string]any) bool {\n\tif s, ok := obj[\"status\"].(string); ok && s == \"complete\" {\n\t\treturn true\n\t}\n\treturn false\n}\n",
		},
		{
			name:     "concrete manager parameter",
			fileName: "sys_wave6_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package syswave6neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc runSnap(snapshotManager *storage.SnapshotManager) bool {\n\treturn snapshotManager != nil\n}\n",
		},
		{
			name:     "direct di instantiation",
			fileName: "sys_wave6_neg_di.go",
			wantType: "di_violation",
			src:      "package syswave6neg\n\nimport \"github.com/zqk-os/zqk/pkg/federation\"\n\nfunc localID(root string) (string, error) {\n\tmgr := federation.NewIdentityManager(root)\n\treturn mgr.GetKernelID()\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "sys_wave6_neg_dup.go",
			wantType: ViolationTypeDuplication,
			src: "package syswave6neg\n\n" +
				"func calcA(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func calcB(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), tc.fileName)
			if err := fileutil.WriteFile(tmpFile, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", tc.fileName, err)
			}
			violations, err := auditor.AuditFile(tmpFile)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", tc.fileName, err)
			}
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
