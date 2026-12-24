// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAuditElevenStragglerZeroQAAST enforces zero blocking ASTAuditor findings
// across every non-test Go source file in the 11 Tier-0/1 packages
// (bootstrap, drifthotspots, infrastructure, operational, packrecord, rollback,
// semantic, sessionpaging, skill, specbuilder, system) and this regression guard itself.
func TestAuditElevenStragglerZeroQAAST(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []string{
		"pkg/bootstrap",
		"pkg/drifthotspots",
		"pkg/infrastructure",
		"pkg/operational",
		"pkg/packrecord",
		"pkg/rollback",
		"pkg/semantic",
		"pkg/sessionpaging",
		"pkg/skill",
		"pkg/specbuilder",
		"pkg/system",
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
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			goFiles = append(goFiles, filepath.Join(relDir, name))
			dirCount++
		}
		if dirCount == 0 {
			t.Fatalf("expected at least one non-test .go file in %s", relDir)
		}
	}
	goFiles = append(goFiles, "pkg/validation/qa/eleven_straggler_zero_qa_ast_regression_test.go")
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

// TestAuditElevenStragglerZeroQAAST_OperationalDynamicProof verifies that a clean
// production Go fixture written on disk passes ASTAuditor.AuditFile with zero
// blocking violations.
func TestAuditElevenStragglerZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	cleanFixture := strings.Join([]string{
		"package cleanfixture",
		"",
		"func removePath(path string, fn func(string) error) error {",
		"\tif err := fn(path); err != nil {",
		"\t\treturn err",
		"\t}",
		"\treturn nil",
		"}",
		"",
	}, "\n")

	fixturePath := filepath.Join(t.TempDir(), "clean_fixture.go")
	if err := fileutil.WriteStandardFile(fixturePath, []byte(cleanFixture)); err != nil {
		t.Fatalf("WriteStandardFile(%s) failed: %v", fixturePath, err)
	}

	violations, err := NewASTAuditor().AuditFile(fixturePath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Fatalf("expected zero blocking violations for clean fixture, got [%s/%s] %s: %s", v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// TestAuditElevenStragglerZeroQAAST_NegativeBoundary ensures ASTAuditor.AuditFile fails closed
// on temp fixtures containing swallowed-error (_ = fileutil.Remove(p)) and oversized-function
// (>100 lines) defects so the zero-finding guard cannot pass vacuously.
func TestAuditElevenStragglerZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	var oversizedBody strings.Builder
	oversizedBody.WriteString("package negbig\n\nfunc tooBig(x int) int {\n")
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&oversizedBody, "\tx += %d\n", i+1)
	}
	oversizedBody.WriteString("\treturn x\n}\n")

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package negerr\n\nimport \"github.com/zqk-os/zqk/pkg/utils/fileutil\"\n\nfunc dropErr(p string) {\n\t_ = fileutil.Remove(p)\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      oversizedBody.String(),
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteStandardFile(fixturePath, []byte(tc.src)); err != nil {
				t.Fatalf("WriteStandardFile(%s) failed: %v", fixturePath, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
			}
			for _, v := range violations {
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking ASTAuditor %q violation for %s, got %v", tc.wantType, tc.name, violations)
		})
	}
}
