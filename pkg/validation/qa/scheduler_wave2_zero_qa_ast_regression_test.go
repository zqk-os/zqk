// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const schedulerWave2RegressionTestRel = "pkg/validation/qa/scheduler_wave2_zero_qa_ast_regression_test.go"

func schedulerWave2TargetFiles() []string {
	return []string{
		"pkg/scheduler/handlers_cap_orchestrator.go",
		"pkg/scheduler/hourglass.go",
		"pkg/scheduler/job_trigger_queue.go",
		"pkg/scheduler/lifecycle_coordination.go",
		"pkg/scheduler/notification_context.go",
		"pkg/scheduler/process_group_manager.go",
	}
}

func assertSchedulerWave2HasFuncDecls(t *testing.T, absPath, relPath string, wantFuncs []string) {
	t.Helper()

	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, absPath, nil, 0)
	if err != nil {
		t.Fatalf("parser.ParseFile(%s) failed: %v", relPath, err)
	}
	found := make(map[string]bool)
	for _, decl := range node.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name != nil {
			found[fn.Name.Name] = true
		}
	}
	for _, want := range wantFuncs {
		if !found[want] {
			t.Errorf("expected refactored helper %q in %s", want, relPath)
		}
	}
}

// TestSchedulerWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 6 Wave-2 remediated pkg/scheduler production files and this guard.
func TestSchedulerWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := schedulerWave2TargetFiles()
	if len(targets) != 6 {
		t.Fatalf("expected 6 Wave-2 target files in pkg/scheduler, got %d", len(targets))
	}

	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, schedulerWave2RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)

	for _, rel := range targets {
		raw, err := fileutil.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		src := string(raw)
		if strings.Contains(src, "//nolint:errcheck") || strings.Contains(src, "//nolint:gocyclo") {
			t.Errorf("%s retains forbidden //nolint:errcheck or //nolint:gocyclo suppression", rel)
		}
	}
}

// TestSchedulerWave2ZeroQAAST_OperationalDynamicProof exercises live ASTAuditor.AuditFile
// and Go AST structural verification across all 6 Wave-2 pkg/scheduler production files.
func TestSchedulerWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	expectedHelpers := map[string][]string{
		"pkg/scheduler/handlers_cap_orchestrator.go": {"resolveCAPStageInstruction", "executeActivePlanDispatches", "collectCriticalTestCasePackages"},
		"pkg/scheduler/hourglass.go":                 {"loadValidCheckinTimer", "processExpiredHourglassTimer", "ensureMissedDeadlineEscalation"},
		"pkg/scheduler/job_trigger_queue.go":         {"acquireDequeueLock", "prepareTriggerBatch", "handleMissingTriggerJob"},
		"pkg/scheduler/lifecycle_coordination.go":    {"buildMissedJobCompletionMap", "reconcileOneStaleTimerJob", "buildHealthMetricData"},
		"pkg/scheduler/notification_context.go":      {"ShouldNotify", "Notify", "cleanupSuppressions"},
		"pkg/scheduler/process_group_manager.go":     {"filterSubprocesses", "waitAndForceKillRemaining", "Shutdown"},
	}

	auditor := NewASTAuditor()
	for _, rel := range schedulerWave2TargetFiles() {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
		assertSchedulerWave2HasFuncDecls(t, absPath, rel, expectedHelpers[rel])
	}
}

func schedulerWave2AssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
	t.Helper()

	tmpFile := filepath.Join(t.TempDir(), fileName)
	if err := fileutil.WriteFile(tmpFile, []byte(src), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", fileName, err)
	}
	violations, err := auditor.AuditFile(tmpFile)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", fileName, err)
	}
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking %s finding for %s, got %+v", wantType, fileName, violations)
}

// TestSchedulerWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on swallowed errors, direct NewStorageContext DI violations, oversized functions,
// long conditional chains, and structural duplication.
func TestSchedulerWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		schedulerWave2AssertSyntheticFinding(
			t, auditor, "sch_w2_neg_swallow.go", "error_handling_debt",
			"package neg\n\nfunc runLock() error { return nil }\n\nfunc run() {\n\t_ = runLock()\n}\n",
		)
	})
	t.Run("direct NewStorageContext instantiation", func(t *testing.T) {
		t.Parallel()
		schedulerWave2AssertSyntheticFinding(
			t, auditor, "sch_w2_neg_di.go", "di_violation",
			"package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc query() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		)
	})
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		schedulerWave2AssertSyntheticFinding(
			t, auditor, "sch_w2_neg_oversized.go", "abstraction_violation",
			buildOversizedFunctionFixture(105),
		)
	})
	t.Run("long conditional chain", func(t *testing.T) {
		t.Parallel()
		schedulerWave2AssertSyntheticFinding(
			t, auditor, "sch_w2_neg_chain.go", "abstraction_violation",
			"package neg\n\nfunc pick(k string) int {\n\tif k == \"a\" {\n\t\treturn 1\n\t} else if k == \"b\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		)
	})
	t.Run("duplicated helper", func(t *testing.T) {
		t.Parallel()
		schedulerWave2AssertSyntheticFinding(
			t, auditor, "sch_w2_neg_dup.go", "duplication_anti_pattern",
			"package neg\n\nfunc loadA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc loadB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n",
		)
	})
}
