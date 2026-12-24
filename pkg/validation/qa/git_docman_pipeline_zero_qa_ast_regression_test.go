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

const (
	minGitDocmanPipelineProdFiles = 35
	gitDocmanPipelineTestFilePath = "pkg/validation/qa/git_docman_pipeline_zero_qa_ast_regression_test.go"
)

var gitDocmanPipelinePackageDirs = []string{
	"pkg/git",
	"pkg/docman",
	"pkg/pipeline",
}

var gitDocmanPipelineRemediatedFiles = []string{
	"pkg/docman/parser.go",
	"pkg/docman/registry.go",
	"pkg/docman/updater.go",
	"pkg/docman/verifier.go",
	"pkg/git/commit.go",
	"pkg/git/facade.go",
	"pkg/git/integration.go",
	"pkg/git/metrics.go",
	"pkg/pipeline/context_budget.go",
	"pkg/pipeline/idle_prevention.go",
	"pkg/pipeline/provision_object_branch_stage.go",
}

func collectGitDocmanPipelineProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	var targets []string
	for _, pkgDir := range gitDocmanPipelinePackageDirs {
		absDir := filepath.Join(repoRoot, pkgDir)
		pkgCount := 0
		walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			relPath, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			targets = append(targets, filepath.ToSlash(relPath))
			pkgCount++
			return nil
		})
		if walkErr != nil {
			t.Fatalf("WalkDir(%s) failed: %v", pkgDir, walkErr)
		}
		if pkgCount == 0 {
			t.Fatalf("expected at least one production .go file in %s", pkgDir)
		}
	}
	sort.Strings(targets)
	return targets
}

func assertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, repoRoot string, relPaths []string) {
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

// TestGitDocmanPipelineZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// recursively across every non-test .go file in pkg/git, pkg/docman, pkg/pipeline, and this test file.
func TestGitDocmanPipelineZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectGitDocmanPipelineProdTargets(t, repoRoot)
	if len(prodTargets) < minGitDocmanPipelineProdFiles {
		t.Fatalf("expected at least %d production .go files across pkg/git, pkg/docman, pkg/pipeline, got %d", minGitDocmanPipelineProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, gitDocmanPipelineTestFilePath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestGitDocmanPipelineZeroQAAST_OperationalDynamicProof audits all 11 live remediated production
// files across pkg/git, pkg/docman, and pkg/pipeline with zero errors and zero blocking findings.
func TestGitDocmanPipelineZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	for _, rel := range gitDocmanPipelineRemediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, err := fileutil.Stat(absPath)
		if err != nil {
			t.Fatalf("Stat(%s) failed: %v", rel, err)
		}
		if info.Size() == 0 {
			t.Errorf("unexpected empty remediated production file: %s", rel)
		}
	}

	assertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, gitDocmanPipelineRemediatedFiles)
}

// TestGitDocmanPipelineZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// strictly enforced by auditing synthetic Go files with deliberate blocking defects in t.TempDir().
func TestGitDocmanPipelineZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_gdp_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runTask() error { return nil }\n\nfunc swallowTask() {\n\t_ = runTask()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "neg_gdp_di_storage_ctx.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_gdp_oversized_func.go",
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
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
