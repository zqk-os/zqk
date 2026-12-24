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

// TestFiveInfraZeroQAAST_StaticFloorInvariant recursively audits every production .go file
// across pkg/gitplumbing, pkg/config, pkg/swarminit, pkg/datacell, and pkg/telemetry
// (plus this regression test file itself) and asserts zero blocking ASTAuditor findings.
func TestFiveInfraZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"pkg/gitplumbing",
		"pkg/config",
		"pkg/swarminit",
		"pkg/datacell",
		"pkg/telemetry",
	}

	var prodFiles []string
	for _, pkgDir := range pkgDirs {
		dirAbs := filepath.Join(repoRoot, pkgDir)
		var pkgFiles []string
		err := filepath.WalkDir(dirAbs, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			pkgFiles = append(pkgFiles, path)
			return nil
		})
		if err != nil {
			t.Fatalf("WalkDir(%s) failed: %v", pkgDir, err)
		}
		if len(pkgFiles) < 1 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodFiles = append(prodFiles, pkgFiles...)
	}

	if len(prodFiles) < 45 {
		t.Fatalf("expected at least 45 production .go files across the 5 packages, got %d", len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, filepath.Join(repoRoot, "pkg/validation/qa/five_infra_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestFiveInfraZeroQAAST_OperationalDynamicProof audits all 16 live remediated production files
// across the 5 infra & telemetry packages with zero parse errors and zero blocking findings.
func TestFiveInfraZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedRelPaths := []string{
		"pkg/config/config.go",
		"pkg/config/project.go",
		"pkg/config/retention_tolerance.go",
		"pkg/datacell/membrane_read_path.go",
		"pkg/datacell/profile_migration_chain.go",
		"pkg/datacell/steward_enqueue_drain.go",
		"pkg/datacell/steward_metrics.go",
		"pkg/gitplumbing/plumbing.go",
		"pkg/swarminit/conversation.go",
		"pkg/swarminit/executors.go",
		"pkg/swarminit/run.go",
		"pkg/telemetry/anonymizer.go",
		"pkg/telemetry/collector.go",
		"pkg/telemetry/hooks.go",
		"pkg/telemetry/llmtranscript/claude_code.go",
		"pkg/telemetry/tracer.go",
	}

	targets := make([]string, 0, len(remediatedRelPaths))
	for _, rel := range remediatedRelPaths {
		targets = append(targets, filepath.Join(repoRoot, rel))
	}

	assertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, targets)
}

// TestFiveInfraZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain fail-closed
// by verifying synthetic Go files with deliberate blocking defects still trigger blocking findings.
func TestFiveInfraZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_five_infra_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc run() error { return nil }\n\nfunc bad() {\n\t_ = run()\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "neg_five_infra_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc extract(m map[string]any, key string) string {\n\tif s, ok := m[key].(string); ok && s != \"\" {\n\t\treturn s\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_five_infra_oversized_func.go",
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

func assertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, repoRoot string, files []string) {
	t.Helper()

	for _, target := range files {
		rel, err := filepath.Rel(repoRoot, target)
		if err != nil {
			rel = target
		}
		violations, err := auditor.AuditFile(target)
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
