// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestFiveServiceZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file recursively under pkg/orchestration,
// pkg/router, pkg/interactive, pkg/mesh, pkg/systemservice, and this test file.
func TestFiveServiceZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"pkg/orchestration",
		"pkg/router",
		"pkg/interactive",
		"pkg/mesh",
		"pkg/systemservice",
	}

	var prodTargets []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := collectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodTargets = append(prodTargets, pkgFiles...)
	}

	if len(prodTargets) < 55 {
		t.Fatalf("expected at least 55 production .go files across the 5 service packages, got %d", len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/five_service_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindings(t, repoRoot, auditTargets)
}

// TestFiveServiceZeroQAAST_OperationalDynamicProof audits all 16 live remediated
// production files across the 5 service packages with zero errors and zero blocking findings.
func TestFiveServiceZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/interactive/session_manager.go",
		"pkg/interactive/template_generator.go",
		"pkg/mesh/multimodal/sentinel.go",
		"pkg/mesh/state_sync.go",
		"pkg/mesh/toolpod.go",
		"pkg/orchestration/manager.go",
		"pkg/orchestration/predictive_spawner.go",
		"pkg/orchestration/worktree_pool.go",
		"pkg/orchestration/worktree_sweeper.go",
		"pkg/router/decision_log.go",
		"pkg/router/gradient_router.go",
		"pkg/router/model_router.go",
		"pkg/router/suggestions.go",
		"pkg/systemservice/cleanup/duplicates.go",
		"pkg/systemservice/cleanup/duplicates_git.go",
		"pkg/systemservice/cleanup/stale_cas.go",
	}

	assertZeroBlockingASTFindings(t, repoRoot, remediatedFiles)
}

// TestFiveServiceZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules
// remain strictly enforced by verifying synthetic violations in temp files trigger
// blocking findings across swallowed errors, concrete storage params, DI violations,
// and oversized functions.
func TestFiveServiceZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runTask() error { return nil }\n\nfunc discardErr() {\n\t_ = runTask()\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "neg_concrete_cas_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc inspect(cas *storage.ContentAddressableStorage) bool {\n\treturn cas != nil\n}\n",
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "neg_di_violation.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openCAS(dir, kind string) any {\n\treturn storage.NewContentAddressableStorage(dir, kind)\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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

func collectProductionGoFiles(t *testing.T, repoRoot, pkgDir string) []string {
	t.Helper()
	rootDir := filepath.Join(repoRoot, pkgDir)
	var files []string
	walkErr := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		files = append(files, rel)
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", pkgDir, walkErr)
	}
	return files
}

func assertZeroBlockingASTFindings(t *testing.T, repoRoot string, relPaths []string) {
	t.Helper()
	auditor := NewASTAuditor()
	for _, rel := range relPaths {
		absPath := filepath.Join(repoRoot, rel)
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func hasBlockingViolationType(violations []Violation, wantType string) bool {
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return true
		}
	}
	return false
}
