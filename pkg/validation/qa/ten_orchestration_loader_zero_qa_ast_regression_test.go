// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAuditTenOrchestrationLoaderZeroQAAST verifies zero blocking ASTAuditor
// findings across every Go file in the ten orchestration & loader packages
// (hivemind, execwrap, dispatch, steer, shovelready, reports, testenvroot,
// stewardbase, loader, adapters) and this regression guard itself.
func TestAuditTenOrchestrationLoaderZeroQAAST(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	packageDirs := []string{
		"pkg/hivemind",
		"pkg/execwrap",
		"pkg/dispatch",
		"pkg/steer",
		"pkg/shovelready",
		"pkg/reports",
		"pkg/testenvroot",
		"pkg/stewardbase",
		"pkg/loader",
		"pkg/adapters",
	}

	var targets []string
	for _, pkgDir := range packageDirs {
		absDir := filepath.Join("..", "..", "..", pkgDir)
		entries, err := fileutil.ReadDir(absDir)
		if err != nil {
			t.Fatalf("ReadDir(%s) failed: %v", pkgDir, err)
		}
		goFileCount := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			targets = append(targets, filepath.Join(pkgDir, entry.Name()))
			goFileCount++
		}
		if goFileCount == 0 {
			t.Fatalf("expected at least one .go file in %s", pkgDir)
		}
	}
	targets = append(targets, "pkg/validation/qa/ten_orchestration_loader_zero_qa_ast_regression_test.go")

	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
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

func assertSyntheticASTDefect(t *testing.T, auditor *ASTAuditor, filename, src, wantType string) {
	t.Helper()
	violations, err := auditor.AuditSource(filename, src)
	if err != nil {
		t.Fatalf("AuditSource(%s) failed: %v", filename, err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) && v.Type == wantType {
			return
		}
	}
	t.Fatalf("expected blocking AST violation type %q in %s, got violations=%v", wantType, filename, violations)
}

// TestAuditTenOrchestrationLoaderZeroQAAST_NegativeBoundary ensures the
// ASTAuditor guard fails closed when presented with synthetic error_handling_debt
// and abstraction_violation defects, proving the regression test cannot pass vacuously.
func TestAuditTenOrchestrationLoaderZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()

	swallowedErrSrc := strings.Join([]string{
		"package synthetic",
		"",
		"func probeLoader() error { return nil }",
		"",
		"func badSwallow() {",
		"\t_ = probeLoader()",
		"}",
	}, "\n")
	assertSyntheticASTDefect(t, auditor, "synthetic_ten_orch_error_debt_test.go", swallowedErrSrc, "error_handling_debt")

	abstractionViolationSrc := strings.Join([]string{
		"package synthetic",
		"",
		"func badChain(x int) string {",
		"\tif x == 1 {",
		"\t\treturn \"one\"",
		"\t} else if x == 2 {",
		"\t\treturn \"two\"",
		"\t} else if x == 3 {",
		"\t\treturn \"three\"",
		"\t} else {",
		"\t\treturn \"other\"",
		"\t}",
		"}",
	}, "\n")
	assertSyntheticASTDefect(t, auditor, "synthetic_ten_orch_abstraction_test.go", abstractionViolationSrc, "abstraction_violation")
}
