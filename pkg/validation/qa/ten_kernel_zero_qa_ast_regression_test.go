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

var tenKernelCorePackages = []string{
	"pkg/kernel",
	"pkg/kernelcas",
	"pkg/skills",
	"pkg/ingestion",
	"pkg/healthcheck",
	"pkg/hivemind",
	"pkg/verification",
	"pkg/concurrency",
	"pkg/testrunner",
	"pkg/systemcheck",
}

const (
	tenKernelMinProductionFiles = 100
	tenKernelRegressionTestRel  = "pkg/validation/qa/ten_kernel_zero_qa_ast_regression_test.go"
)

func collectProductionGoFilesRecursive(t *testing.T, repoRoot, pkgRel string) []string {
	t.Helper()
	absPkgDir := filepath.Join(repoRoot, pkgRel)
	var files []string
	walkErr := filepath.WalkDir(absPkgDir, func(path string, d fs.DirEntry, err error) error {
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
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", pkgRel, walkErr)
	}
	sort.Strings(files)
	return files
}

func assertZeroBlockingQAAST(t *testing.T, auditor *ASTAuditor, repoRoot string, relPaths []string) {
	t.Helper()
	for _, rel := range relPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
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

func resolveTenKernelRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestTenKernelZeroQAAST_StaticFloorInvariant recursively walks every non-test .go file
// across all 10 Tier-0/1 kernel and verification packages plus this regression test file
// itself, asserting minimum file-count floors and zero blocking ASTAuditor findings.
func TestTenKernelZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()
	repoRoot := resolveTenKernelRepoRoot(t)

	var targets []string
	for _, pkgRel := range tenKernelCorePackages {
		pkgFiles := collectProductionGoFilesRecursive(t, repoRoot, pkgRel)
		if len(pkgFiles) < 1 {
			t.Fatalf("expected at least 1 production .go file in %s, got 0", pkgRel)
		}
		targets = append(targets, pkgFiles...)
	}
	if len(targets) < tenKernelMinProductionFiles {
		t.Fatalf("expected at least %d production .go files across 10 core packages, got %d", tenKernelMinProductionFiles, len(targets))
	}

	targets = append(targets, tenKernelRegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingQAAST(t, NewASTAuditor(), repoRoot, targets)
}

// TestTenKernelZeroQAAST_OperationalDynamicProof dynamically audits live representative
// remediated files from all 10 Tier-0/1 packages with zero errors and zero blocking findings.
func TestTenKernelZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()
	repoRoot := resolveTenKernelRepoRoot(t)

	representatives := []string{
		"pkg/kernel/intake/membrane.go",
		"pkg/kernelcas/compose/evaluate.go",
		"pkg/skills/mutation/engine.go",
		"pkg/ingestion/adapters/translator.go",
		"pkg/healthcheck/monitors/autonomy_inbox.go",
		"pkg/hivemind/providers/neo4j.go",
		"pkg/verification/matrix/scanners/pattern.go",
		"pkg/concurrency/locked_call.go",
		"pkg/testrunner/stream.go",
		"pkg/systemcheck/autofix/rule_loader.go",
	}

	assertZeroBlockingQAAST(t, NewASTAuditor(), repoRoot, representatives)
}

// TestTenKernelZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// fail-closed by auditing synthetic Go files in t.TempDir() containing deliberate
// blocking qa_ast violations and verifying blocking findings are reported.
func TestTenKernelZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_ten_kernel_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runCheck() error { return nil }\n\nfunc swallow() {\n\t_ = runCheck()\n}\n",
		},
		{
			name:     "god function exceeding 100 lines",
			fileName: "neg_ten_kernel_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(108),
		},
		{
			name:     "direct service instantiation di violation",
			fileName: "neg_ten_kernel_di_violation.go",
			wantType: "di_violation",
			src:      "package neg\n\nfunc initBad() {\n\t_ = storage.NewStorageContext()\n}\n",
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
