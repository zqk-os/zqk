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
	cmdObjectWave3RegressionRelPath = "pkg/validation/qa/cmd_object_wave3_final_zero_qa_ast_regression_test.go"
	cmdObjectWave3OversizedLines    = 105
)

func cmdObjectWave3TargetRelPaths() []string {
	return []string{
		"cmd/zqk/object/activate.go",
		"cmd/zqk/object/bulk_create.go",
		"cmd/zqk/object/bulk_delete.go",
		"cmd/zqk/object/cli_dynamic_test_helper.go",
		"cmd/zqk/object/core_delete_reason.go",
		"cmd/zqk/object/count.go",
		"cmd/zqk/object/count_helpers.go",
		"cmd/zqk/object/daemon.go",
		"cmd/zqk/object/delete.go",
		"cmd/zqk/object/discovery_membrane.go",
		"cmd/zqk/object/draft_sweep.go",
		"cmd/zqk/object/export.go",
		"cmd/zqk/object/get_object_view_helpers.go",
		"cmd/zqk/object/get_reference_resolver_overlay.go",
		"cmd/zqk/object/kind.go",
		"cmd/zqk/object/kind_validate_prerun.go",
		"cmd/zqk/object/lifecycle_updater.go",
		"cmd/zqk/object/list_coordination.go",
		"cmd/zqk/object/list_helpers.go",
		"cmd/zqk/object/list_output.go",
		"cmd/zqk/object/move.go",
		"cmd/zqk/object/namespace_scope.go",
		"cmd/zqk/object/object_id_args.go",
		"cmd/zqk/object/park.go",
		"cmd/zqk/object/policy_studio.go",
		"cmd/zqk/object/pplan_helpers.go",
		"cmd/zqk/object/related.go",
		"cmd/zqk/object/rename.go",
		"cmd/zqk/object/requirements.go",
		"cmd/zqk/object/scheduler_guard.go",
		"cmd/zqk/object/template.go",
		"cmd/zqk/object/update_all.go",
	}
}

func assertCmdObjectWave3ZeroFindings(t *testing.T, includeRegressionTest bool) (string, []string) {
	t.Helper()

	repoRoot := filepath.Join("..", "..", "..")
	targets := cmdObjectWave3TargetRelPaths()
	if len(targets) != 32 {
		t.Fatalf("expected 32 Wave 3 target files, got %d", len(targets))
	}
	auditTargets := append([]string(nil), targets...)
	if includeRegressionTest {
		auditTargets = append(auditTargets, cmdObjectWave3RegressionRelPath)
	}
	sort.Strings(auditTargets)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
	return repoRoot, targets
}

// TestCmdObjectWave3FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 32 Wave 3 tail files in cmd/zqk/object and this regression test itself.
func TestCmdObjectWave3FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	assertCmdObjectWave3ZeroFindings(t, true)
}

// TestCmdObjectWave3FinalZeroQAAST_OperationalDynamicProof dynamically audits all 32
// remediated Wave 3 files for zero //nolint suppressions, zero direct NewStorageContext /
// NewGroupingStorageContext DI calls, and intact CLI/service entrypoints.
func TestCmdObjectWave3FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot, targets := assertCmdObjectWave3ZeroFindings(t, false)

	expectedEntrypoints := map[string]bool{
		"NewActivateCmd":                   false,
		"NewBulkCreateCmd":                 false,
		"NewBulkDeleteCmd":                 false,
		"NewCountCmd":                      false,
		"NewDaemonCmd":                     false,
		"NewDeleteCmd":                     false,
		"NewExportCmd":                     false,
		"NewKindCmd":                       false,
		"NewMoveCmd":                       false,
		"NewParkCmd":                       false,
		"NewRelatedCmd":                    false,
		"NewRenameCmd":                     false,
		"NewTemplateCmd":                   false,
		"SuggestDSLTokens":                 false,
		"EvaluateDSLExpression":            false,
		"RunPolicyStudioDryRun":            false,
		"RunPriorityPlanCompleteUpdater":   false,
		"RunPriorityPlanActivationUpdater": false,
		"RegisterDynamicKindCommands":      false,
		"SetPackKindRegistrar":             false,
	}

	fset := token.NewFileSet()
	for _, rel := range targets {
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
		inspectCmdObjectWave3FileAST(t, rel, parsed, expectedEntrypoints)
	}

	for sym, seen := range expectedEntrypoints {
		if !seen {
			t.Errorf("expected symbol %s not found across Wave 3 cmd/zqk/object files", sym)
		}
	}
}

func inspectCmdObjectWave3FileAST(t *testing.T, rel string, parsed *ast.File, expectedEntrypoints map[string]bool) {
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
			if node.Sel != nil && (node.Sel.Name == "NewStorageContext" || node.Sel.Name == "NewGroupingStorageContext") {
				t.Errorf("forbidden direct %s reference in %s", node.Sel.Name, rel)
			}
		}
		return true
	})
}

// TestCmdObjectWave3FinalZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails
// closed on synthetic Go anti-patterns matching every debt class eliminated in Wave 3.
func TestCmdObjectWave3FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_object_w3_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package objneg\n\nfunc runStep() error { return nil }\n\nfunc caller() {\n\t_ = runStep()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "cmd_object_w3_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdObjectWave3OversizedLines),
		},
		{
			name:     "concrete storage parameter",
			fileName: "cmd_object_w3_neg_concrete_storage.go",
			wantType: "abstraction_violation",
			src:      "package objneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc readItem(sp *storage.FileObjectStorage) bool {\n\treturn sp != nil\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_object_w3_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package objneg\n\nfunc pick(n int) string {\n\tif n == 1 {\n\t\treturn \"a\"\n\t} else if n == 2 {\n\t\treturn \"b\"\n\t} else {\n\t\treturn \"c\"\n\t}\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_object_w3_neg_di_storage_ctx.go",
			wantType: "di_violation",
			src:      "package objneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc makeCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "direct NewGroupingStorageContext DI violation",
			fileName: "cmd_object_w3_neg_di_group_ctx.go",
			wantType: "di_violation",
			src:      "package objneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc makeGroupCtx() any {\n\treturn pkgctx.NewGroupingStorageContext(0)\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "cmd_object_w3_neg_duplication.go",
			wantType: ViolationTypeDuplication,
			src: "package objneg\n\n" +
				"func firstPass(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func secondPass(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
