// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestAuditDiagAccumPredGraphZeroQAAST enforces zero blocking ASTAuditor findings
// across every Go source and test file in pkg/diagnostics, pkg/accumulator,
// pkg/predicate, pkg/graph, and this regression guard itself.
func TestAuditDiagAccumPredGraphZeroQAAST(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []string{
		"pkg/diagnostics",
		"pkg/accumulator",
		"pkg/predicate",
		"pkg/graph",
	}

	var targets []string
	for _, pkgDir := range targetDirs {
		matches, err := filepath.Glob(filepath.Join(repoRoot, pkgDir, "*.go"))
		if err != nil {
			t.Fatalf("glob %s failed: %v", pkgDir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("expected Go files under %s, found none", pkgDir)
		}
		targets = append(targets, matches...)
	}
	targets = append(targets, filepath.Join(repoRoot, "pkg/validation/qa/diag_accum_pred_graph_zero_qa_ast_regression_test.go"))
	sort.Strings(targets)

	for _, target := range targets {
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
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestAuditDiagAccumPredGraphZeroQAAST_NegativeBoundary ensures ASTAuditor fails closed
// when presented with synthetic error_handling_debt and abstraction_violation defects.
func TestAuditDiagAccumPredGraphZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func sampleOp() (int, error) { return 0, nil }",
		"",
		"func badPattern(n int) int {",
		"\t_, _ = sampleOp()",
		"\tif n == 1 {",
		"\t\treturn 1",
		"\t} else if n == 2 {",
		"\t\treturn 2",
		"\t} else {",
		"\t\treturn 3",
		"\t}",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_diag_accum_pred_graph_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}

	var foundErrorDebt, foundAbstraction bool
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		switch v.Type {
		case "error_handling_debt":
			foundErrorDebt = true
		case "abstraction_violation":
			foundAbstraction = true
		}
	}
	if !foundErrorDebt || !foundAbstraction {
		t.Fatalf("expected both error_handling_debt and abstraction_violation findings, got violations=%v", violations)
	}
}
