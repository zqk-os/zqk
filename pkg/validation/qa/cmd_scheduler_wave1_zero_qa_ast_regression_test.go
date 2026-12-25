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

const cmdSchedulerWave1RegressionTestRel = "pkg/validation/qa/cmd_scheduler_wave1_zero_qa_ast_regression_test.go"

var cmdSchedulerWave1TargetRelPaths = []string{
	"cmd/zqk/scheduler/convergence_agent_prompt.go",
	"cmd/zqk/scheduler/convergence_nest.go",
	"cmd/zqk/scheduler/daemon_stdio.go",
	"cmd/zqk/scheduler/scheduler_status_trigger.go",
	"cmd/zqk/scheduler/show_history_helpers.go",
	"cmd/zqk/scheduler/submit.go",
	"cmd/zqk/scheduler/test_failures_analyze_pipeline.go",
	"cmd/zqk/scheduler/test_failures_convergence.go",
}

// TestCmdSchedulerWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 8 Plan 210 cmd/zqk/scheduler Wave 1 hotspots plus this regression guard itself.
func TestCmdSchedulerWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), cmdSchedulerWave1TargetRelPaths...)
	auditTargets = append(auditTargets, cmdSchedulerWave1RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSchedulerWave1ZeroQAAST_OperationalDynamicProof dynamically audits all 8 remediated
// cmd/zqk/scheduler Wave 1 production files and validates a clean refactored scheduler fixture
// via ASTAuditor.
func TestCmdSchedulerWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, cmdSchedulerWave1TargetRelPaths)

	cleanFixture := `package schedclean

import "errors"

func classifyState(running, inProcess bool) string {
	switch {
	case !running:
		return "stopped"
	case inProcess:
		return "in_process"
	default:
		return "daemon"
	}
}

func checkErr(fn func() error) error {
	if err := fn(); err != nil {
		return err
	}
	return errors.New("ok")
}
`
	tmpFile := filepath.Join(t.TempDir(), "cmd_scheduler_wave1_clean_fixture.go")
	if err := fileutil.WriteFile(tmpFile, []byte(cleanFixture), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile clean fixture failed: %v", err)
	}
	assertZeroBlockingASTFindingsForFile(t, auditor, tmpFile, "cmd_scheduler_wave1_clean_fixture.go")
}

// TestCmdSchedulerWave1ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed across all 5 anti-pattern classes eliminated in Plan 210 cmd/zqk/scheduler Wave 1.
func TestCmdSchedulerWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "sched_wave1_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package schedneg\n\nfunc readFlag() (string, error) { return \"\", nil }\n\nfunc dropErr() {\n\t_, _ = readFlag()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "sched_wave1_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package schedneg\n\nfunc selectMode(running, inProc bool) string {\n\tif !running {\n\t\treturn \"stopped\"\n\t} else if inProc {\n\t\treturn \"inproc\"\n\t} else {\n\t\treturn \"daemon\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "sched_wave1_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "sched_wave1_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package schedneg\n\nfunc readNote(m map[string]any) string {\n\tif val, ok := m[\"note\"].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "direct di instantiation",
			fileName: "sched_wave1_neg_di.go",
			wantType: "di_violation",
			src:      "package schedneg\n\ntype pkgctx struct{}\n\nfunc (pkgctx) NewStorageContext() any { return nil }\n\nfunc openCtx(p pkgctx) any {\n\treturn p.NewStorageContext()\n}\n",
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
