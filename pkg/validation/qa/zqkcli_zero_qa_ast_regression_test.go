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

const zqkcliQAMinProdFiles = 20

func zqkcliQACollectProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	zqkcliRoot := filepath.Join(repoRoot, "pkg", "zqkcli")
	var relPaths []string
	walkErr := filepath.WalkDir(zqkcliRoot, func(path string, d fs.DirEntry, err error) error {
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
		t.Fatalf("WalkDir(%s) failed: %v", zqkcliRoot, walkErr)
	}
	if len(relPaths) < zqkcliQAMinProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/zqkcli, got %d", zqkcliQAMinProdFiles, len(relPaths))
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestZQKCLIZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file under pkg/zqkcli and this regression test itself.
func TestZQKCLIZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := zqkcliQACollectProdRelPaths(t, repoRoot)
	auditTargets = append(auditTargets, "pkg/validation/qa/zqkcli_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestZQKCLIZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor across
// all 16 remediated production files in pkg/zqkcli (pkg/zqkcli transitively imports
// pkg/validation/qa, so live pkg/zqkcli behavior is exercised directly via pkg/zqkcli tests).
func TestZQKCLIZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/zqkcli/bulk.go",
		"pkg/zqkcli/cli_example_generator.go",
		"pkg/zqkcli/count.go",
		"pkg/zqkcli/count_parallel.go",
		"pkg/zqkcli/create.go",
		"pkg/zqkcli/delete.go",
		"pkg/zqkcli/get.go",
		"pkg/zqkcli/list.go",
		"pkg/zqkcli/list_all_helpers.go",
		"pkg/zqkcli/list_coordination.go",
		"pkg/zqkcli/list_grouping.go",
		"pkg/zqkcli/list_helpers.go",
		"pkg/zqkcli/list_object_spec.go",
		"pkg/zqkcli/list_output.go",
		"pkg/zqkcli/next_id_helpers.go",
		"pkg/zqkcli/scheduler_guard.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestZQKCLIZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go violations so the pkg/zqkcli zero-debt guard cannot pass vacuously.
func TestZQKCLIZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "zqkcli_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package zqkclineg\n\nfunc runCmd() error { return nil }\n\nfunc caller() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "zqkcli_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package zqkclineg\n\nfunc pick(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "zqkcli_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
