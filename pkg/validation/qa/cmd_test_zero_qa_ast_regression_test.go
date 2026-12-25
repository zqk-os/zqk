// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdTestQAMinProdFiles       = 11
	cmdTestQAOversizedLineCount = 105
	cmdTestQARegressionTestRel  = "pkg/validation/qa/cmd_test_zero_qa_ast_regression_test.go"
)

// TestCmdTestZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every production .go file under cmd/zqk/test plus this regression test itself.
func TestCmdTestZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFiles(t, repoRoot, "cmd/zqk/test")
	if len(prodFiles) < cmdTestQAMinProdFiles {
		t.Fatalf("expected at least %d production .go files under cmd/zqk/test, got %d", cmdTestQAMinProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, cmdTestQARegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdTestZeroQAAST_OperationalDynamicProof dynamically runs NewASTAuditor across
// all 7 remediated production files in cmd/zqk/test (cmd/zqk/test is a CLI package so
// live command behavior is verified directly via cmd/zqk/test unit/integration tests).
func TestCmdTestZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/test/bind.go",
		"cmd/zqk/test/dashboard.go",
		"cmd/zqk/test/dashboard_views.go",
		"cmd/zqk/test/discover.go",
		"cmd/zqk/test/identify_parallel.go",
		"cmd/zqk/test/impacted.go",
		"cmd/zqk/test/tui_port.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdTestZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed on
// synthetic anti-pattern fixtures (swallowed errors, direct storage construction,
// concrete storage parameters, oversized functions, duplicated statement blocks,
// conditional chains, and verbose map extractions).
func TestCmdTestZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_test_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package cmdtestneg\n\nfunc runCmd() error { return nil }\n\nfunc dropErr() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "direct NewStorageContext instantiation",
			fileName: "cmd_test_neg_new_storage_ctx.go",
			wantType: "di_violation",
			src:      "package cmdtestneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openStorage(root string) {\n\t_ = storage.NewStorageContext(root)\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "cmd_test_neg_concrete_storage_param.go",
			wantType: "abstraction_violation",
			src:      "package cmdtestneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc inspectStore(s *storage.FileObjectStorage) bool {\n\treturn s != nil\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_test_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdTestQAOversizedLineCount),
		},
		{
			name:     "duplicated statements",
			fileName: "cmd_test_neg_duplicate_stmts.go",
			wantType: ViolationTypeDuplication,
			src: "package cmdtestneg\n\n" +
				"func computeAlpha(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func computeBeta(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
		},
		{
			name:     "conditional chain",
			fileName: "cmd_test_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package cmdtestneg\n\nfunc selectView(v string) int {\n\tif v == \"active\" {\n\t\treturn 1\n\t} else if v == \"regression\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_test_neg_verbose_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package cmdtestneg\n\nfunc extractTitle(m map[string]any) string {\n\tif val, ok := m[\"title\"].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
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
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
