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

func assertZeroBlockingQAASTFindings(t *testing.T, auditor *ASTAuditor, label, absPath string) {
	t.Helper()

	violations, err := auditor.AuditFile(absPath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", label, err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", label, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// TestResourceHygieneZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file in pkg/resourcehygiene and this regression guard.
func TestResourceHygieneZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	rhRelDir := filepath.Join("pkg", "resourcehygiene")
	rhAbsDir := filepath.Join(repoRoot, rhRelDir)

	entries, err := fileutil.ReadDir(rhAbsDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", rhRelDir, err)
	}

	var prodFiles []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		prodFiles = append(prodFiles, filepath.Join(rhRelDir, name))
	}

	if len(prodFiles) < 10 {
		t.Fatalf("expected at least 10 production .go files in %s, got %d", rhRelDir, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "resourcehygiene_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, relPath := range auditTargets {
		absPath := filepath.Join(repoRoot, relPath)
		assertZeroBlockingQAASTFindings(t, auditor, relPath, absPath)
	}
}

// TestResourceHygieneZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// against the refactored stream_compaction.go and telemetry.go targets yields zero errors
// and zero blocking findings.
func TestResourceHygieneZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := []string{
		filepath.Join("pkg", "resourcehygiene", "stream_compaction.go"),
		filepath.Join("pkg", "resourcehygiene", "telemetry.go"),
	}

	auditor := NewASTAuditor()
	for _, relPath := range targets {
		absPath := filepath.Join(repoRoot, relPath)
		assertZeroBlockingQAASTFindings(t, auditor, relPath, absPath)
	}
}

// TestResourceHygieneZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// active by auditing synthetic Go files with a swallowed error and an oversized god function.
func TestResourceHygieneZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_resourcehygiene_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc inspect() (int, error) { return 0, nil }\n\nfunc dropErr() {\n\t_, _ = inspect()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_resourcehygiene_oversized_func.go",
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
