// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"testing"
)

func schedulerWave3QATargetFiles() []string {
	return []string{
		"pkg/scheduler/pid_file.go",
		"pkg/scheduler/handlers_cap_stages.go",
		"pkg/scheduler/handlers_callback_listener.go",
		"pkg/scheduler/handlers_retention_tolerance.go",
		"pkg/scheduler/handlers_retention_max_count.go",
		"pkg/scheduler/job_management.go",
		"pkg/scheduler/job_log_paths.go",
		"pkg/scheduler/handlers_metrics_cleanup.go",
		"pkg/scheduler/lifecycle_watchers.go",
		"pkg/scheduler/handlers_scheduler_job_retention.go",
	}
}

// TestSchedulerWave3ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 10 Wave 3 pkg/scheduler hotspot files and this regression test itself.
func TestSchedulerWave3ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := schedulerWave3QATargetFiles()
	if len(targets) != 10 {
		t.Fatalf("expected 10 Wave 3 target files in pkg/scheduler, got %d", len(targets))
	}
	auditTargets := append(targets, "pkg/validation/qa/scheduler_wave3_zero_qa_ast_regression_test.go")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestSchedulerWave3ZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// across all 10 remediated Wave 3 pkg/scheduler production files via resolved absolute paths.
func TestSchedulerWave3ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	targets := schedulerWave3QATargetFiles()
	absTargets := make([]string, 0, len(targets))
	repoRoot := filepath.Join("..", "..", "..")
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		absTargets = append(absTargets, absPath)
	}
	assertZeroBlockingASTFindingsForPaths(t, NewASTAuditor(), repoRoot, absTargets)
}

func schedulerWave3AssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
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

// TestSchedulerWave3ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on every anti-pattern class remediated in Wave 3.
func TestSchedulerWave3ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(105))
	})
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_swallow.go", "error_handling_debt", "package neg\n\nfunc cleanup() error { return nil }\n\nfunc run() {\n\t_ = cleanup()\n}\n")
	})
	t.Run("long conditional chain", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc pick(k string) int {\n\tif k == \"a\" {\n\t\treturn 1\n\t} else if k == \"b\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n"
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_chain.go", "abstraction_violation", src)
	})
	t.Run("direct storage context instantiation", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc run() any {\n\treturn pkgctx.NewStorageContext()\n}\n"
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_di.go", "di_violation", src)
	})
	t.Run("concrete storage parameter", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc run(storageCtx *pkgctx.StorageContext) {}\n"
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_iface.go", "abstraction_violation", src)
	})
	t.Run("verbose map extraction", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc extract(m map[string]any) string {\n\tif id, ok := m[\"id\"].(string); ok && id != \"\" {\n\t\treturn id\n\t}\n\treturn \"\"\n}\n"
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_map.go", "abstraction_violation", src)
	})
	t.Run("duplicated helper", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc readA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc readB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n"
		schedulerWave3AssertSyntheticFinding(t, auditor, "sched_wave3_neg_dup.go", "duplication_anti_pattern", src)
	})
}
