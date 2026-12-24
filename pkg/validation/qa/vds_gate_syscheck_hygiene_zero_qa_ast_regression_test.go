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

// TestAuditVDSGateSyscheckHygieneZeroQAAST enforces zero blocking ASTAuditor findings
// across every Go source file in pkg/vds, pkg/gate, pkg/systemcheck, pkg/processhygiene,
// and this regression guard itself.
func TestAuditVDSGateSyscheckHygieneZeroQAAST(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []string{
		"pkg/vds",
		"pkg/gate",
		"pkg/systemcheck",
		"pkg/processhygiene",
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
	goFiles = append(goFiles, "pkg/validation/qa/vds_gate_syscheck_hygiene_zero_qa_ast_regression_test.go")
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

// TestAuditVDSGateSyscheckHygieneZeroQAAST_NegativeBoundary ensures ASTAuditor fails closed
// on synthetic error_handling_debt and abstraction_violation defects so the zero-finding guard
// cannot pass vacuously.
func TestAuditVDSGateSyscheckHygieneZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "vds_gate_negative_err_test.go",
			wantType: "error_handling_debt",
			src:      "package negerr\n\nfunc readItem() (string, error) { return \"\", nil }\n\nfunc dropErr() {\n\t_, _ = readItem()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "vds_gate_negative_chain_test.go",
			wantType: "abstraction_violation",
			src:      "package negchain\n\nfunc classify(x int) string {\n\tif x < 0 {\n\t\treturn \"neg\"\n\t} else if x == 0 {\n\t\treturn \"zero\"\n\t} else {\n\t\treturn \"pos\"\n\t}\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := auditor.AuditSource(tc.fileName, tc.src)
			if err != nil {
				t.Fatalf("AuditSource(%s) failed: %v", tc.fileName, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %v", tc.wantType, tc.name, violations)
		})
	}
}
