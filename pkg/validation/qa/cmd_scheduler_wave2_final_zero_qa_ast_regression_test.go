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

const (
	cmdSchedulerWave2FinalSelfRelPath   = "pkg/validation/qa/cmd_scheduler_wave2_final_zero_qa_ast_regression_test.go"
	cmdSchedulerWave2OversizedLineCount = 108
)

func cmdSchedulerWave2FinalTargetFiles() []string {
	return []string{
		"cmd/zqk/scheduler/autonomy_synthetic_telemetry.go",
		"cmd/zqk/scheduler/convergence_agent_prompt_recommendation.go",
		"cmd/zqk/scheduler/escalate.go",
		"cmd/zqk/scheduler/ide_paste_automation.go",
		"cmd/zqk/scheduler/issues_bundle_health_cmd.go",
		"cmd/zqk/scheduler/record_cvs_orchestrate_run.go",
		"cmd/zqk/scheduler/scheduler_activity.go",
		"cmd/zqk/scheduler/scheduler_commands.go",
		"cmd/zqk/scheduler/scheduler_config_cmd.go",
		"cmd/zqk/scheduler/scheduler_core.go",
		"cmd/zqk/scheduler/scheduler_daemon.go",
		"cmd/zqk/scheduler/scheduler_health.go",
		"cmd/zqk/scheduler/scheduler_state.go",
		"cmd/zqk/scheduler/scheduler_stop.go",
		"cmd/zqk/scheduler/scheduler_wait.go",
		"cmd/zqk/scheduler/service_cmd.go",
		"cmd/zqk/scheduler/show_activity_helpers.go",
		"cmd/zqk/scheduler/skip_window_cmd.go",
		"cmd/zqk/scheduler/test_failures_convergence_overseer.go",
		"cmd/zqk/scheduler/test_failures_list.go",
		"cmd/zqk/scheduler/test_failures_rerun.go",
	}
}

// TestCmdSchedulerWave2FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 21 remediated Wave-2 production files in cmd/zqk/scheduler and this regression test.
func TestCmdSchedulerWave2FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := append([]string(nil), cmdSchedulerWave2FinalTargetFiles()...)
	if len(targets) != 21 {
		t.Fatalf("expected 21 Wave-2 target files in cmd/zqk/scheduler, got %d", len(targets))
	}
	targets = append(targets, cmdSchedulerWave2FinalSelfRelPath)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdSchedulerWave2FinalZeroQAAST_OperationalDynamicProof audits all 21 Wave-2
// production files in cmd/zqk/scheduler via resolved absolute paths and verifies a clean audit pass.
func TestCmdSchedulerWave2FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := cmdSchedulerWave2FinalTargetFiles()
	absTargets := make([]string, 0, len(targets))
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		absTargets = append(absTargets, absPath)
	}

	assertZeroBlockingASTFindingsForPaths(t, NewASTAuditor(), repoRoot, absTargets)
}

// TestCmdSchedulerWave2FinalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, direct NewStorageContext DI violations,
// oversized functions, and duplicated helper bodies.
func TestCmdSchedulerWave2FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_sched_w2_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package cmdschedneg\n\nfunc flushState() error { return nil }\n\nfunc ignoreFlush() {\n\t_ = flushState()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_sched_w2_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package cmdschedneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "cmd_sched_w2_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSchedulerWave2OversizedLineCount),
		},
		{
			name:     "duplicated helper body",
			fileName: "cmd_sched_w2_neg_dup_helper.go",
			wantType: "duplication_anti_pattern",
			src: "package cmdschedneg\n\n" +
				"func readStrA(m map[string]any, key string) string {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, ok := v.(string)\n\tif !ok {\n\t\treturn \"\"\n\t}\n\treturn s\n}\n\n" +
				"func readStrB(m map[any]any, key string) string {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, ok := v.(string)\n\tif !ok {\n\t\treturn \"\"\n\t}\n\treturn s\n}\n",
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
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
