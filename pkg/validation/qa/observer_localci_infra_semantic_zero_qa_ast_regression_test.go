// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestObsLocalCIInfraSemanticZeroQAAST_StaticFloorInvariant recursively audits every
// production .go file across pkg/observer, pkg/localci, pkg/infrastructure, and
// pkg/semantic (plus this regression test file itself) and asserts zero blocking
// ASTAuditor findings.
func TestObsLocalCIInfraSemanticZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := obsLocalCIRepoRoot()
	pkgDirs := []string{
		"pkg/observer",
		"pkg/localci",
		"pkg/infrastructure",
		"pkg/semantic",
	}

	var prodFiles []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := obsLocalCICollectProdGoFiles(t, repoRoot, pkgDir)
		prodFiles = append(prodFiles, pkgFiles...)
	}

	if len(prodFiles) < 35 {
		t.Fatalf("expected at least 35 production .go files across the 4 packages, got %d", len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, filepath.Join(repoRoot, "pkg/validation/qa/observer_localci_infra_semantic_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	obsLocalCIAssertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestObsLocalCIInfraSemanticZeroQAAST_OperationalDynamicProof audits all 10 live
// remediated production files across pkg/observer, pkg/localci, pkg/infrastructure,
// and pkg/semantic with zero parse errors and zero blocking findings.
func TestObsLocalCIInfraSemanticZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := obsLocalCIRepoRoot()
	remediatedRelPaths := []string{
		"pkg/infrastructure/drivers/kafka/driver.go",
		"pkg/infrastructure/drivers/kafka/hardened_driver.go",
		"pkg/localci/checkout.go",
		"pkg/localci/demote.go",
		"pkg/observer/events.go",
		"pkg/observer/graph_populate.go",
		"pkg/observer/semantic.go",
		"pkg/observer/stream_file_lock.go",
		"pkg/observer/stream_tee.go",
		"pkg/semantic/graph/planner.go",
	}

	targets := make([]string, 0, len(remediatedRelPaths))
	for _, rel := range remediatedRelPaths {
		targets = append(targets, filepath.Join(repoRoot, rel))
	}

	obsLocalCIAssertZeroBlockingASTFindings(t, NewASTAuditor(), repoRoot, targets)
}

// TestObsLocalCIInfraSemanticZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor
// rules remain fail-closed by verifying synthetic Go files with deliberate blocking
// defects still trigger blocking findings.
func TestObsLocalCIInfraSemanticZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_obs_localci_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc run() error { return nil }\n\nfunc bad() {\n\t_ = run()\n}\n",
		},
		{
			name:     "unmanaged goroutine",
			fileName: "neg_obs_localci_unmanaged_go.go",
			wantType: "concurrency_violation",
			src:      "package neg\n\nfunc bad() {\n\tgo func() {}()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_obs_localci_oversized_func.go",
			wantType: "abstraction_violation",
			src:      obsLocalCIBuildOversizedFunctionFixture(105),
		},
		{
			name:     "long conditional chain",
			fileName: "neg_obs_localci_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(x int) int {\n\tif x == 1 {\n\t\treturn 1\n\t} else if x == 2 {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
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
				if v.Type == tc.wantType && obsLocalCIIsBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}

func obsLocalCIRepoRoot() string {
	return filepath.Join("..", "..", "..")
}

func obsLocalCICollectProdGoFiles(t *testing.T, repoRoot, pkgDir string) []string {
	t.Helper()

	dirAbs := filepath.Join(repoRoot, pkgDir)
	var pkgFiles []string
	err := filepath.WalkDir(dirAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		pkgFiles = append(pkgFiles, path)
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", pkgDir, err)
	}
	if len(pkgFiles) < 1 {
		t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
	}
	return pkgFiles
}

func obsLocalCIAssertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, repoRoot string, files []string) {
	t.Helper()

	for _, target := range files {
		rel, err := filepath.Rel(repoRoot, target)
		if err != nil {
			rel = target
		}
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if obsLocalCIIsBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func obsLocalCIIsBlockingASTSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

func obsLocalCIBuildOversizedFunctionFixture(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package neg\n\nfunc oversized() int {\n\tx := 0\n")
	for i := 0; i < bodyLines; i++ {
		fmt.Fprintf(&b, "\tx += %d\n", i+1)
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}
