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

// TestAuditTier0Packages_ZeroQAASTFindings enforces zero blocking ASTAuditor findings
// across every Go source file in pkg/workflowpack, pkg/safepath, pkg/process,
// pkg/walutil, and this regression guard itself.
func TestAuditTier0Packages_ZeroQAASTFindings(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []string{
		"pkg/workflowpack",
		"pkg/safepath",
		"pkg/process",
		"pkg/walutil",
	}

	var goFiles []string
	for _, relDir := range targetDirs {
		absDir := filepath.Join(repoRoot, relDir)
		entries, err := fileutil.ReadDir(absDir)
		if err != nil {
			t.Fatalf("ReadDir(%s) failed: %v", relDir, err)
		}
		dirCount := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			goFiles = append(goFiles, filepath.Join(relDir, entry.Name()))
			dirCount++
		}
		if dirCount == 0 {
			t.Fatalf("expected at least one .go file in %s", relDir)
		}
	}
	goFiles = append(goFiles, "pkg/validation/qa/tier0_zero_qa_ast_regression_test.go")
	sort.Strings(goFiles)

	auditor := NewASTAuditor()
	for _, relPath := range goFiles {
		absPath := filepath.Join(repoRoot, relPath)
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", relPath, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST finding in %s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestAuditTier0Packages_NegativeBoundary ensures ASTAuditor fails closed on
// a synthetic swallowed-error violation so the zero-finding guard cannot pass vacuously.
func TestAuditTier0Packages_NegativeBoundary(t *testing.T) {
	t.Parallel()

	src := "package tier0neg\n\nfunc readVal() (int, error) { return 0, nil }\n\nfunc swallow() {\n\t_, _ = readVal()\n}\n"
	violations, err := NewASTAuditor().AuditSource("tier0_negative_boundary_test.go", src)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking ASTAuditor violation for synthetic swallowed error, got %v", violations)
}
