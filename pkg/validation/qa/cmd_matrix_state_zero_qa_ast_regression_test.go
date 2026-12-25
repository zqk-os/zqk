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

const cmdMatrixStateQAMinProdFiles = 18

func collectCmdMatrixStateProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	dirs := []string{
		filepath.Join("cmd", "zqk", "matrix"),
		filepath.Join("cmd", "zqk", "state"),
	}
	var relPaths []string
	for _, dir := range dirs {
		absDir := filepath.Join(repoRoot, dir)
		walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			relPaths = append(relPaths, filepath.ToSlash(rel))
			return nil
		})
		if walkErr != nil {
			t.Fatalf("WalkDir(%s) failed: %v", absDir, walkErr)
		}
	}
	if len(relPaths) < cmdMatrixStateQAMinProdFiles {
		t.Fatalf("expected at least %d production .go files under cmd/zqk/matrix & cmd/zqk/state, got %d", cmdMatrixStateQAMinProdFiles, len(relPaths))
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestCmdMatrixStateZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test .go file under cmd/zqk/matrix and cmd/zqk/state,
// plus this regression test file itself.
func TestCmdMatrixStateZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := collectCmdMatrixStateProdRelPaths(t, repoRoot)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_matrix_state_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdMatrixStateZeroQAAST_OperationalDynamicProof audits all 15 remediated
// production files across cmd/zqk/matrix and cmd/zqk/state with zero errors
// and zero blocking AST findings.
func TestCmdMatrixStateZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/matrix/dimensions.go",
		"cmd/zqk/matrix/evaluate.go",
		"cmd/zqk/matrix/get.go",
		"cmd/zqk/matrix/inventory.go",
		"cmd/zqk/matrix/list.go",
		"cmd/zqk/matrix/remediation.go",
		"cmd/zqk/matrix/report.go",
		"cmd/zqk/matrix/stamp.go",
		"cmd/zqk/matrix/update.go",
		"cmd/zqk/matrix/verify.go",
		"cmd/zqk/state/journal.go",
		"cmd/zqk/state/stream.go",
		"cmd/zqk/state/tree.go",
		"cmd/zqk/state/tsdb.go",
		"cmd/zqk/state/tsdb_reader.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdMatrixStateZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// across 5 synthetic anti-pattern categories so the cmd/zqk/matrix & cmd/zqk/state
// zero-debt guard cannot pass vacuously.
func TestCmdMatrixStateZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error via blank identifier",
			fileName: "matrix_state_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package matrixstateneg\n\nfunc runMatrixOp() error { return nil }\n\nfunc caller() {\n\t_ = runMatrixOp()\n}\n",
		},
		{
			name:     "swallowed flag error multi-return",
			fileName: "matrix_state_neg_multireturn.go",
			wantType: "error_handling_debt",
			src:      "package matrixstateneg\n\nfunc readFlag() (string, error) { return \"ok\", nil }\n\nfunc useFlag() string {\n\tv, _ := readFlag()\n\treturn v\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "matrix_state_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package matrixstateneg\n\nfunc pickFormat(k int) string {\n\tif k == 1 {\n\t\treturn \"json\"\n\t} else if k == 2 {\n\t\treturn \"yaml\"\n\t} else {\n\t\treturn \"table\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "matrix_state_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "matrix_state_neg_di.go",
			wantType: "di_violation",
			src:      "package matrixstateneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openDirect(dir, kind string) any {\n\treturn storage.NewContentAddressableStorage(dir, kind)\n}\n",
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
