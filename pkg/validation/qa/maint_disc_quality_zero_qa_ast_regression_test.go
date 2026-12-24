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
	minMaintDiscQualityProdFiles   = 20
	maintDiscQualityOversizedLines = 105
)

var maintDiscQualityPackageDirs = []string{
	"pkg/maintenance",
	"pkg/testdiscovery",
	"pkg/quality",
}

var maintDiscQualityRemediatedFiles = []string{
	"pkg/maintenance/git.go",
	"pkg/quality/cef_pack_builder.go",
	"pkg/quality/matrix_csv_reader.go",
	"pkg/quality/matrix_get.go",
	"pkg/quality/matrix_registry.go",
	"pkg/quality/matrix_update.go",
	"pkg/quality/sentinel_pipeline.go",
	"pkg/testdiscovery/cache.go",
	"pkg/testdiscovery/engine.go",
	"pkg/testdiscovery/go_discoverer.go",
	"pkg/testdiscovery/receipt.go",
}

func collectMaintDiscQualityProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	var targets []string
	for _, pkgDir := range maintDiscQualityPackageDirs {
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

// TestMaintDiscQualityZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file in pkg/maintenance, pkg/testdiscovery, and pkg/quality plus this
// regression test file itself.
func TestMaintDiscQualityZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectMaintDiscQualityProdTargets(t, repoRoot)
	if len(prodTargets) < minMaintDiscQualityProdFiles {
		t.Fatalf("expected at least %d production .go files across maintenance/testdiscovery/quality, got %d", minMaintDiscQualityProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/maint_disc_quality_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, rel := range auditTargets {
		violations, err := auditor.AuditFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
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

// TestMaintDiscQualityZeroQAAST_OperationalDynamicProof audits all 11 live remediated production
// files across pkg/maintenance, pkg/testdiscovery, and pkg/quality with zero errors and zero
// blocking findings.
func TestMaintDiscQualityZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditor := NewASTAuditor()

	for _, rel := range maintDiscQualityRemediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, statErr := fileutil.Stat(absPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", rel, statErr)
		}
		if info.Size() == 0 {
			t.Errorf("unexpected empty remediated source file: %s", rel)
		}
		violations, auditErr := auditor.AuditFile(absPath)
		if auditErr != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("dynamic audit found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestMaintDiscQualityZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed when
// presented with deliberate blocking violations in isolated temporary Go source files.
func TestMaintDiscQualityZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_mdq_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runTask() error { return nil }\n\nfunc discardTask() {\n\t_ = runTask()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_mdq_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(maintDiscQualityOversizedLines),
		},
		{
			name:     "3-branch conditional chain",
			fileName: "neg_mdq_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(x int) string {\n\tif x == 1 {\n\t\treturn \"one\"\n\t} else if x == 2 {\n\t\treturn \"two\"\n\t} else if x == 3 {\n\t\treturn \"three\"\n\t}\n\treturn \"other\"\n}\n",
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
