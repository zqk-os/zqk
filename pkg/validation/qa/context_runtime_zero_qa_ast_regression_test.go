// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	pkgruntime "github.com/zqk-os/zqk/pkg/runtime"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func contextRuntimeIsBlockingSeverity(severity string) bool {
	switch strings.ToLower(severity) {
	case "critical", "error", "high", "medium":
		return true
	default:
		return false
	}
}

func contextRuntimeCollectNonTestGoFiles(t *testing.T, repoRoot, pkgRelDir string, minFiles int) []string {
	t.Helper()

	absDir := filepath.Join(repoRoot, pkgRelDir)
	entries, err := fileutil.ReadDir(absDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", absDir, err)
	}

	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, filepath.Join(pkgRelDir, name))
	}

	if len(files) < minFiles {
		t.Fatalf("expected at least %d non-test .go files in %s, got %d", minFiles, pkgRelDir, len(files))
	}
	return files
}

func contextRuntimeAssertZeroBlockingFindings(t *testing.T, repoRoot string, relPaths []string) {
	t.Helper()

	auditor := NewASTAuditor()
	for _, relPath := range relPaths {
		absPath := filepath.Join(repoRoot, relPath)
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", relPath, err)
		}
		for _, v := range violations {
			if contextRuntimeIsBlockingSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func contextRuntimeBuildOversizedFuncFixture(lineCount int) string {
	var b strings.Builder
	b.WriteString("package neg\n\nfunc oversizedContextRuntimeFunc(n int) int {\n")
	for i := 0; i < lineCount; i++ {
		b.WriteString("\tn += ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString("\n")
	}
	b.WriteString("\treturn n\n}\n")
	return b.String()
}

// TestContextRuntimeZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go source file in Tier-0 pkg/context and pkg/runtime and this test itself.
func TestContextRuntimeZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := make([]string, 0, 20)
	auditTargets = append(auditTargets, contextRuntimeCollectNonTestGoFiles(t, repoRoot, filepath.Join("pkg", "context"), 16)...)
	auditTargets = append(auditTargets, contextRuntimeCollectNonTestGoFiles(t, repoRoot, filepath.Join("pkg", "runtime"), 3)...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "context_runtime_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	contextRuntimeAssertZeroBlockingFindings(t, repoRoot, auditTargets)
}

// TestContextRuntimeZeroQAAST_OperationalDynamicProof verifies representative Tier-0
// pkg/context and pkg/runtime behavior alongside live AST auditing of all 7 remediated files.
func TestContextRuntimeZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		filepath.Join("pkg", "context", "blocking_check_context.go"),
		filepath.Join("pkg", "context", "cache_context.go"),
		filepath.Join("pkg", "context", "listeners.go"),
		filepath.Join("pkg", "context", "pipeline.go"),
		filepath.Join("pkg", "context", "validation_context.go"),
		filepath.Join("pkg", "runtime", "goroutine_manager.go"),
		filepath.Join("pkg", "runtime", "helpers.go"),
	}
	contextRuntimeAssertZeroBlockingFindings(t, repoRoot, remediatedFiles)

	blockingCtx := pkgctx.NewBlockingCheckContext(repoRoot, "update", "goal", "GOAL-1")
	blockingCtx.SetState(pkgctx.StateProcessing)
	if got := blockingCtx.GetState(); got != pkgctx.StateProcessing {
		t.Fatalf("BlockingCheckContext state mismatch: want %s, got %s", pkgctx.StateProcessing, got)
	}

	invCtx := pkgctx.NewCacheInvalidationContext([]string{"OBJ-1"}, repoRoot, "proof").WithContext(pkgctx.NewSystemContext())
	invCtx.SetState(pkgctx.StateCompleted)
	if invCtx.GetContext() == nil || invCtx.GetState() != pkgctx.StateCompleted {
		t.Fatalf("CacheInvalidationContext failed operational check: ctx=%v state=%s", invCtx.GetContext(), invCtx.GetState())
	}

	freshCtx := pkgctx.NewCacheFreshnessContext(repoRoot, "proof", "update").WithContext(pkgctx.NewSystemContext())
	if freshCtx.GetContext() == nil || freshCtx.GetState() != pkgctx.StatePending {
		t.Fatalf("CacheFreshnessContext failed operational check: ctx=%v state=%s", freshCtx.GetContext(), freshCtx.GetState())
	}

	valCtx := pkgctx.NewValidationContext(repoRoot).WithContext(pkgctx.NewSystemContext())
	res, err := pkgctx.WaitForResult(pkgctx.ProcessContext(valCtx), 5*time.Second)
	if err != nil {
		t.Fatalf("WaitForResult(ProcessContext) failed: %v", err)
	}
	if res == nil || res.State != pkgctx.StateCompleted {
		t.Fatalf("expected completed pipeline result, got %+v", res)
	}

	svc := pkgruntime.NewBaseService(nil)
	gm := svc.GetGoroutineManager()
	doneCh := make(chan struct{})
	id, _, startErr := gm.Start(pkgruntime.GoroutineConfig{
		Name:     "context_runtime_proof_worker",
		Purpose:  "verify goroutine manager lifecycle after qa_ast remediation",
		Category: "worker",
	}, func(_ context.Context) error {
		close(doneCh)
		return nil
	})
	if startErr != nil {
		t.Fatalf("GoroutineManager.Start failed: %v", startErr)
	}
	if id == "" {
		t.Fatalf("expected non-empty goroutine ID")
	}
	<-doneCh
	if stopErr := svc.Stop(); stopErr != nil {
		t.Fatalf("BaseService.Stop failed: %v", stopErr)
	}
	if gm.TotalStarted() != 1 || gm.TotalStopped() != 1 || gm.ActiveCount() != 0 {
		t.Fatalf("unexpected goroutine stats: started=%d stopped=%d active=%d", gm.TotalStarted(), gm.TotalStopped(), gm.ActiveCount())
	}
	if stats := gm.GetRuntimeStats(); len(stats) == 0 {
		t.Fatalf("expected non-empty runtime stats map")
	}
}

// TestContextRuntimeZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go files containing swallowed errors, oversized (>100-line) functions, and
// structural duplication so the zero-debt guard cannot pass vacuously.
func TestContextRuntimeZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_ctx_runtime_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runLocked() error { return nil }\n\nfunc dropErr() {\n\t_ = runLocked()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_ctx_runtime_god_func.go",
			wantType: "abstraction_violation",
			src:      contextRuntimeBuildOversizedFuncFixture(105),
		},
		{
			name:     "structural duplication",
			fileName: "neg_ctx_runtime_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package neg\n\nfunc dupA(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\td := c + 4\n\treturn d\n}\n\nfunc dupB(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\td := c + 4\n\treturn d\n}\n",
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteStandardFile(fixturePath, []byte(tc.src)); err != nil {
				t.Fatalf("WriteStandardFile(%s) failed: %v", fixturePath, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && contextRuntimeIsBlockingSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
