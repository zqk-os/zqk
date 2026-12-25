// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const schedulerWave1OversizedLineCount = 105

func schedulerWave1TargetRelPaths() []string {
	return []string{
		"pkg/scheduler/handlers_cap_stage_gates.go",
		"pkg/scheduler/job_execution.go",
		"pkg/scheduler/job_state_registry.go",
		"pkg/scheduler/metrics.go",
	}
}

// TestSchedulerWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings and zero //nolint suppressions across all 4 Wave-1 hotspot files in pkg/scheduler
// and this regression test itself.
func TestSchedulerWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := schedulerWave1TargetRelPaths()
	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/scheduler_wave1_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)

	for _, rel := range targets {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		raw, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		if strings.Contains(string(raw), "//nolint") {
			t.Errorf("unexpected //nolint suppression in %s", rel)
		}
	}
}

// TestSchedulerWave1ZeroQAAST_OperationalDynamicProof dynamically audits all 4 live Wave-1
// pkg/scheduler files via absolute paths and verifies a complete, zero-blocking audit pass.
func TestSchedulerWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	targets := schedulerWave1TargetRelPaths()
	if len(targets) != 4 {
		t.Fatalf("expected 4 Wave-1 target files in pkg/scheduler, got %d", len(targets))
	}

	repoRoot := filepath.Join("..", "..", "..")

	auditor := NewASTAuditor()
	auditedCount := 0
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
		auditedCount++
	}
	if auditedCount != len(targets) {
		t.Fatalf("expected to audit %d files, audited %d", len(targets), auditedCount)
	}
}

// TestSchedulerWave1ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic Go files written to t.TempDir() for every Wave-1 violation category.
func TestSchedulerWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "scheduler_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc flushState() error { return nil }\n\nfunc run() {\n\t_ = flushState()\n}\n",
		},
		{
			name:     "direct NewStorageContext instantiation",
			fileName: "scheduler_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc listJobs() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "scheduler_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport storagepkg \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc runTx(txWrapper *storagepkg.TransactionalStorageWrapper) {}\n",
		},
		{
			name:     "oversized god function",
			fileName: "scheduler_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(schedulerWave1OversizedLineCount),
		},
		{
			name:     "long conditional chain",
			fileName: "scheduler_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc pick(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "duplicated statement sequence",
			fileName: "scheduler_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src: "package neg\n\n" +
				"func first(a, b int) int {\n\tx := a + 1\n\ty := b + 2\n\tz := x + y\n\treturn z\n}\n\n" +
				"func second(a, b int) int {\n\tx := a + 1\n\ty := b + 2\n\tz := x + y\n\treturn z + 1\n}\n",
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
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
