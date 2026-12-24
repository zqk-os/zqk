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

// TestAuditTwelveSecurityGovernanceZeroQAAST enforces zero blocking ASTAuditor findings
// across every Go source file in the 12 security & governance packages
// (outboundguard, entitlements, gitevidence, dna, audit, crypto, httpheaders,
// integrity, consensus, precommit, supervision, license) and this regression guard itself.
func TestAuditTwelveSecurityGovernanceZeroQAAST(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []string{
		"pkg/outboundguard",
		"pkg/entitlements",
		"pkg/gitevidence",
		"pkg/dna",
		"pkg/audit",
		"pkg/crypto",
		"pkg/httpheaders",
		"pkg/integrity",
		"pkg/consensus",
		"pkg/precommit",
		"pkg/supervision",
		"pkg/license",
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
	goFiles = append(goFiles, "pkg/validation/qa/twelve_security_governance_zero_qa_ast_regression_test.go")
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

// TestAuditTwelveSecurityGovernanceZeroQAAST_NegativeBoundary ensures ASTAuditor fails closed on
// synthetic error_handling_debt and abstraction_violation defects so the guard cannot pass vacuously.
func TestAuditTwelveSecurityGovernanceZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		src      string
		wantType string
	}{
		{
			name:     "swallowed error",
			fileName: "twelve_secgov_neg_err_test.go",
			src:      "package negerr\n\nfunc readVal() (int, error) { return 0, nil }\n\nfunc swallow() {\n\t_, _ = readVal()\n}\n",
			wantType: "error_handling_debt",
		},
		{
			name:     "long conditional chain",
			fileName: "twelve_secgov_neg_chain_test.go",
			src:      "package negchain\n\nfunc classify(x int) string {\n\tif x == 1 {\n\t\treturn \"one\"\n\t} else if x == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
			wantType: "abstraction_violation",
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
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking ASTAuditor %q violation, got %v", tc.wantType, violations)
		})
	}
}
