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

// TestAuditSixKernelServiceZeroQAAST verifies zero blocking ASTAuditor findings
// across every Go source and test file in pkg/translation, pkg/specialization,
// pkg/metricsrecording, pkg/verification, pkg/datacellregistry, pkg/specorigination,
// and this regression guard itself.
func TestAuditSixKernelServiceZeroQAAST(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")

	packageDirs := []string{
		"pkg/translation",
		"pkg/specialization",
		"pkg/metricsrecording",
		"pkg/verification",
		"pkg/datacellregistry",
		"pkg/specorigination",
	}

	var targets []string
	for _, pkgDir := range packageDirs {
		entries, err := fileutil.ReadDir(filepath.Join(repoRoot, pkgDir))
		if err != nil {
			t.Fatalf("ReadDir(%s) failed: %v", pkgDir, err)
		}
		found := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			targets = append(targets, filepath.Join(pkgDir, entry.Name()))
			found++
		}
		if found == 0 {
			t.Fatalf("expected at least one .go file in %s", pkgDir)
		}
	}
	targets = append(targets, "pkg/validation/qa/six_kernel_service_zero_qa_ast_regression_test.go")
	sort.Strings(targets)

	for _, rel := range targets {
		violations, err := auditor.AuditFile(filepath.Join(repoRoot, rel))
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

// TestAuditSixKernelServiceZeroQAAST_NegativeBoundary ensures ASTAuditor fails closed
// when presented with synthetic error_handling_debt and abstraction_violation defects.
func TestAuditSixKernelServiceZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func loadSpec() (string, error) { return \"\", nil }",
		"",
		"func badSwallowAndChain(code int) int {",
		"\t_, _ = loadSpec()",
		"\tif code == 1 {",
		"\t\treturn 1",
		"\t} else if code == 2 {",
		"\t\treturn 2",
		"\t} else {",
		"\t\treturn 3",
		"\t}",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_six_kernel_service_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	var foundErrorDebt, foundAbstraction bool
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		if v.Type == "error_handling_debt" {
			foundErrorDebt = true
		}
		if v.Type == "abstraction_violation" {
			foundAbstraction = true
		}
	}
	if !foundErrorDebt || !foundAbstraction {
		t.Fatalf("expected both error_handling_debt and abstraction_violation findings, got violations=%v", violations)
	}
}
