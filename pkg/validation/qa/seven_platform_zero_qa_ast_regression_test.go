// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	minSevenPlatformProdFiles  = 25
	oversizedFixtureLineBudget = 105
)

var sevenPlatformPackageDirs = []string{
	"pkg/contractchange",
	"pkg/convergerollup",
	"pkg/prime",
	"pkg/relay",
	"pkg/testservices",
	"pkg/testutil",
	"pkg/zqkenv",
}

func collectSevenPlatformProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	var targets []string
	for _, pkgDir := range sevenPlatformPackageDirs {
		absDir := filepath.Join(repoRoot, pkgDir)
		pkgCount := 0
		walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			relPath, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			targets = append(targets, filepath.ToSlash(relPath))
			pkgCount++
			return nil
		})
		if walkErr != nil {
			t.Fatalf("WalkDir(%s) failed: %v", pkgDir, walkErr)
		}
		if pkgCount == 0 {
			t.Fatalf("expected at least one production .go file in %s", pkgDir)
		}
	}
	sort.Strings(targets)
	return targets
}

// TestSevenPlatformZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file in the 7 platform packages and this regression test itself.
func TestSevenPlatformZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectSevenPlatformProdTargets(t, repoRoot)
	if len(prodTargets) < minSevenPlatformProdFiles {
		t.Fatalf("expected at least %d production .go files across 7 platform packages, got %d", minSevenPlatformProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/seven_platform_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, rel := range auditTargets {
		violations, err := auditor.AuditFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestSevenPlatformZeroQAAST_OperationalDynamicProof verifies deterministic sorted target
// discovery and clean dynamic auditing of representative non-empty production files from each
// of the 7 platform packages.
func TestSevenPlatformZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	firstPass := collectSevenPlatformProdTargets(t, repoRoot)
	secondPass := collectSevenPlatformProdTargets(t, repoRoot)
	if len(firstPass) != len(secondPass) || !sort.StringsAreSorted(firstPass) {
		t.Fatalf("expected deterministic sorted targets: len1=%d len2=%d sorted=%v", len(firstPass), len(secondPass), sort.StringsAreSorted(firstPass))
	}
	for i := range firstPass {
		if firstPass[i] != secondPass[i] {
			t.Fatalf("non-deterministic target ordering at %d: %q != %q", i, firstPass[i], secondPass[i])
		}
	}

	auditor := NewASTAuditor()
	coveredPackages := make(map[string]bool, len(sevenPlatformPackageDirs))
	for _, rel := range firstPass {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, statErr := fileutil.Stat(absPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", rel, statErr)
		}
		if info.Size() == 0 {
			t.Errorf("unexpected empty production source file: %s", rel)
		}
		violations, auditErr := auditor.AuditFile(absPath)
		if auditErr != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("dynamic audit found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
		for _, pkgDir := range sevenPlatformPackageDirs {
			if strings.HasPrefix(rel, pkgDir+"/") {
				coveredPackages[pkgDir] = true
			}
		}
	}
	for _, pkgDir := range sevenPlatformPackageDirs {
		if !coveredPackages[pkgDir] {
			t.Errorf("package %s had no audited production files", pkgDir)
		}
	}
}

// TestSevenPlatformZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// when presented with synthetic blocking violations written into an isolated temporary directory.
func TestSevenPlatformZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_seven_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runCheck() error { return nil }\n\nfunc discardCheck() {\n\t_ = runCheck()\n}\n",
		},
		{
			name:     "god function exceeding line budget",
			fileName: "neg_seven_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(oversizedFixtureLineBudget),
		},
		{
			name:     "verbose map extraction",
			fileName: "neg_seven_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc extractKey(m map[string]any, key string) string {\n\tif val, ok := m[key].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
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
