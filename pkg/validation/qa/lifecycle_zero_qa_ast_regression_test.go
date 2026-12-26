// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestLifecycleZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go source file in Tier-0 pkg/lifecycle and this regression test itself.
func TestLifecycleZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	lifecycleDir := filepath.Join(repoRoot, "pkg", "lifecycle")
	entries, err := fileutil.ReadDir(lifecycleDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", lifecycleDir, err)
	}

	var auditTargets []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		auditTargets = append(auditTargets, filepath.Join("pkg", "lifecycle", name))
	}

	if len(auditTargets) < 14 {
		t.Fatalf("expected at least 14 non-test .go files in pkg/lifecycle, got %d", len(auditTargets))
	}

	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "lifecycle_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, relPath := range auditTargets {
		absPath := filepath.Join(repoRoot, relPath)
		violations, auditErr := auditor.AuditFile(absPath)
		if auditErr != nil {
			t.Fatalf("AuditFile(%s) failed: %v", relPath, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestLifecycleZeroQAAST_OperationalDynamicProof verifies live ASTAuditor.AuditFile execution
// across representative remediated Tier-0 pkg/lifecycle production files.
func TestLifecycleZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	representativeFiles := []string{
		filepath.Join("pkg", "lifecycle", "criterion.go"),
		filepath.Join("pkg", "lifecycle", "dependency_propagation.go"),
		filepath.Join("pkg", "lifecycle", "hooks.go"),
		filepath.Join("pkg", "lifecycle", "stage_membrane.go"),
		filepath.Join("pkg", "lifecycle", "wal_reconcile.go"),
	}

	auditor := NewASTAuditor()
	for _, relPath := range representativeFiles {
		absPath := filepath.Join(repoRoot, relPath)
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) returned error: %v", relPath, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Fatalf("expected 0 blocking findings in %s, got [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestLifecycleZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go files containing swallowed errors, direct NewStorageContext DI violations,
// and oversized (>100-line) functions so the zero-debt guard cannot pass vacuously.
func TestLifecycleZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_lifecycle_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc appendEntry() error { return nil }\n\nfunc dropErr() {\n\t_ = appendEntry()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "neg_lifecycle_di_violation.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badDI() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_lifecycle_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
