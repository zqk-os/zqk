// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdWorkflowMinProdFiles      = 12
	cmdWorkflowOversizedFuncSize = 105
)

// TestCmdWorkflowZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file under cmd/zqk/workflow and this regression test itself.
func TestCmdWorkflowZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, "cmd/zqk/workflow")
	if len(prodFiles) < cmdWorkflowMinProdFiles {
		t.Fatalf("expected at least %d production .go files under cmd/zqk/workflow, got %d", cmdWorkflowMinProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_workflow_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdWorkflowZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor and Go AST
// structural contract checks across all remediated production files under cmd/zqk/workflow,
// verifying zero //nolint suppressions, zero direct NewStorageContext calls, and intact CLI entrypoints.
func TestCmdWorkflowZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/workflow/add.go",
		"cmd/zqk/workflow/check.go",
		"cmd/zqk/workflow/coach.go",
		"cmd/zqk/workflow/gen_trace_pipeline.go",
		"cmd/zqk/workflow/next.go",
		"cmd/zqk/workflow/tree.go",
		"cmd/zqk/workflow/whats_next.go",
		"cmd/zqk/workflow/whats_next_render.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)

	expectedEntrypoints := map[string]bool{
		"NewAddCmd":                   false,
		"NewCheckCmd":                 false,
		"NewCoachCmd":                 false,
		"NewGenTracePipelineCmd":      false,
		"NewNextCmd":                  false,
		"NewWhatsNextCmd":             false,
		"NewDependencyTreeResolver":   false,
		"GenerateTracePipelineBundle": false,
	}

	fset := token.NewFileSet()
	for _, rel := range remediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		srcBytes, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		if strings.Contains(string(srcBytes), "//nolint") {
			t.Errorf("unexpected //nolint suppression in %s", rel)
		}

		parsed, err := parser.ParseFile(fset, absPath, srcBytes, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		inspectCmdWorkflowFileAST(t, rel, parsed, expectedEntrypoints)
	}

	for sym, seen := range expectedEntrypoints {
		if !seen {
			t.Errorf("expected CLI entrypoint or exported symbol %s not found across remediated cmd/zqk/workflow files", sym)
		}
	}
}

func inspectCmdWorkflowFileAST(t *testing.T, rel string, parsed *ast.File, expectedEntrypoints map[string]bool) {
	t.Helper()

	ast.Inspect(parsed, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Recv == nil && node.Name != nil {
				if _, tracked := expectedEntrypoints[node.Name.Name]; tracked {
					expectedEntrypoints[node.Name.Name] = true
				}
			}
		case *ast.SelectorExpr:
			if node.Sel != nil && node.Sel.Name == "NewStorageContext" {
				t.Errorf("forbidden direct NewStorageContext reference in %s", rel)
			}
		}
		return true
	})
}

// TestCmdWorkflowZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go violations matching the debt classes eliminated from cmd/zqk/workflow.
func TestCmdWorkflowZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_workflow_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package workflowneg\n\nfunc runStep() error { return nil }\n\nfunc caller() {\n\t_ = runStep()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_workflow_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package workflowneg\n\nfunc choose(n int) string {\n\tif n == 1 {\n\t\treturn \"one\"\n\t} else if n == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_workflow_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package workflowneg\n\nfunc readTitle(m map[string]any) string {\n\tif t, ok := m[\"title\"].(string); ok && t != \"\" {\n\t\treturn t\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_workflow_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdWorkflowOversizedFuncSize),
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_workflow_neg_di.go",
			wantType: "di_violation",
			src:      "package workflowneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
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
				t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
