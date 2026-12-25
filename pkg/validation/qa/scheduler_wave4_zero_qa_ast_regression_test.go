// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"
)

const schedulerWave4QAExpectedFileCount = 16

func schedulerWave4QATargetFiles() []string {
	return []string{
		"pkg/scheduler/cap_heartbeat_seed.go",
		"pkg/scheduler/convergence_testbundle.go",
		"pkg/scheduler/escalation_provider.go",
		"pkg/scheduler/handlers_audit_aggregation_session.go",
		"pkg/scheduler/handlers_cap_dispatch.go",
		"pkg/scheduler/handlers_cap_heartbeat.go",
		"pkg/scheduler/handlers_emergency_manager.go",
		"pkg/scheduler/handlers_idle_cleanup.go",
		"pkg/scheduler/handlers_retention_cleanup.go",
		"pkg/scheduler/handlers_run_wrapper_execution.go",
		"pkg/scheduler/handlers_run_wrapper_retry.go",
		"pkg/scheduler/job_execution_coordination.go",
		"pkg/scheduler/policy_engine.go",
		"pkg/scheduler/scheduler.go",
		"pkg/scheduler/skip_window.go",
		"pkg/scheduler/swarm_worker.go",
	}
}

func schedulerWave4QALoadTargets(t *testing.T) (string, []string) {
	t.Helper()

	repoRoot := filepath.Join("..", "..", "..")
	targets := schedulerWave4QATargetFiles()
	if len(targets) != schedulerWave4QAExpectedFileCount {
		t.Fatalf("expected %d Wave 4 target files in pkg/scheduler, got %d", schedulerWave4QAExpectedFileCount, len(targets))
	}
	return repoRoot, targets
}

// TestSchedulerWave4ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 16 pkg/scheduler Wave 4 hotspot production files and this
// regression guard itself.
func TestSchedulerWave4ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot, targets := schedulerWave4QALoadTargets(t)
	auditTargets := append(targets, "pkg/validation/qa/scheduler_wave4_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestSchedulerWave4ZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// over absolute file paths for every refactored pkg/scheduler Wave 4 hotspot file.
func TestSchedulerWave4ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot, targets := schedulerWave4QALoadTargets(t)
	auditor := NewASTAuditor()
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
	}
}

func schedulerWave4QAAssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
	t.Helper()

	violations, err := auditor.AuditSource(fileName, src)
	if err != nil {
		t.Fatalf("AuditSource(%s) failed: %v", fileName, err)
	}
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking %s finding for %s, got %+v", wantType, fileName, violations)
}

// TestSchedulerWave4ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on every anti-pattern class eliminated in pkg/scheduler Wave 4.
func TestSchedulerWave4ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "scheduler_wave4_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc saveState() error { return nil }\n\nfunc run() {\n\t_ = saveState()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "scheduler_wave4_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"example.com/pkg/context\"\n\nfunc run() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "scheduler_wave4_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport pkgctx \"example.com/pkg/context\"\n\nfunc cleanup(storageCtx *pkgctx.StorageContext) {\n\t_ = storageCtx\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "scheduler_wave4_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "duplicated statement sequence",
			fileName: "scheduler_wave4_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package neg\n\nfunc readA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc readB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "scheduler_wave4_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(code int) string {\n\tif code == 1 {\n\t\treturn \"a\"\n\t} else if code == 2 {\n\t\treturn \"b\"\n\t} else {\n\t\treturn \"c\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "scheduler_wave4_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc readID(m map[string]any) string {\n\tif id, ok := m[\"id\"].(string); ok && id != \"\" {\n\t\treturn id\n\t}\n\treturn \"\"\n}\n",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			schedulerWave4QAAssertSyntheticFinding(t, auditor, tc.fileName, tc.wantType, tc.src)
		})
	}
}
