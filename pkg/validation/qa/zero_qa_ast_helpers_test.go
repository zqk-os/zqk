// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"testing"
)

// assertZeroBlockingASTFindingsForFile audits a single file at absPath and fails
// the test if AuditFile returns an error or any blocking AST violation.
// displayPath is used in diagnostic messages for readable failure output.
func assertZeroBlockingASTFindingsForFile(t *testing.T, auditor *ASTAuditor, absPath, displayPath string) {
	t.Helper()

	if auditor == nil {
		auditor = NewASTAuditor()
	}
	violations, err := auditor.AuditFile(absPath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", displayPath, err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", displayPath, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// assertZeroBlockingASTFindingsForRelPaths audits each path in relPaths relative to repoRoot.
func assertZeroBlockingASTFindingsForRelPaths(t *testing.T, auditor *ASTAuditor, repoRoot string, relPaths []string) {
	t.Helper()

	if auditor == nil {
		auditor = NewASTAuditor()
	}
	for _, rel := range relPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
	}
}

// assertZeroBlockingASTFindingsForPaths audits each target path (absolute or repo-prefixed),
// formatting diagnostics relative to baseRoot when possible.
func assertZeroBlockingASTFindingsForPaths(t *testing.T, auditor *ASTAuditor, baseRoot string, targets []string) {
	t.Helper()

	if auditor == nil {
		auditor = NewASTAuditor()
	}
	for _, target := range targets {
		rel, err := filepath.Rel(baseRoot, target)
		if err != nil {
			rel = target
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, target, rel)
	}
}

// TestZeroQAASTHelpers_SelfAudit verifies this shared helper file itself has zero blocking AST findings.
func TestZeroQAASTHelpers_SelfAudit(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, []string{
		"pkg/validation/qa/zero_qa_ast_helpers_test.go",
	})
}
