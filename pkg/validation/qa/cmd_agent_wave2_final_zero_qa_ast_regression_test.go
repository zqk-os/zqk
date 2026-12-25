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
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdAgentWave2FinalSelfRelPath   = "pkg/validation/qa/cmd_agent_wave2_final_zero_qa_ast_regression_test.go"
	cmdAgentWave2MinProdFiles       = 42
	cmdAgentWave2OversizedLineCount = 108
)

var cmdAgentWave1ExcludedBasenames = map[string]bool{
	"orchestrate_run.go":  true,
	"chat_responder.go":   true,
	"execute.go":          true,
	"hook_pre_command.go": true,
	"recover.go":          true,
}

func cmdAgentWave2FinalRemediatedFiles() []string {
	return []string{
		"cmd/zqk/agent/boot.go",
		"cmd/zqk/agent/cap_wait.go",
		"cmd/zqk/agent/continuation_hook.go",
		"cmd/zqk/agent/evaluate.go",
		"cmd/zqk/agent/guiding_step.go",
		"cmd/zqk/agent/hook.go",
		"cmd/zqk/agent/hook_pre_edit.go",
		"cmd/zqk/agent/hook_session_start.go",
		"cmd/zqk/agent/loop_guard.go",
		"cmd/zqk/agent/new.go",
		"cmd/zqk/agent/next.go",
		"cmd/zqk/agent/orchestrate.go",
		"cmd/zqk/agent/orchestrate_reuse.go",
		"cmd/zqk/agent/orchestrate_run_helpers.go",
		"cmd/zqk/agent/prepare_context.go",
		"cmd/zqk/agent/prepared_context.go",
		"cmd/zqk/agent/seat_worker.go",
		"cmd/zqk/agent/status.go",
		"cmd/zqk/agent/sync_loop.go",
		"cmd/zqk/agent/synthesize_skill.go",
		"cmd/zqk/agent/usage.go",
	}
}

func collectCmdAgentWave2FinalTargets(t *testing.T, repoRoot string) []string {
	t.Helper()
	allProd := collectProductionGoFilesRecursive(t, repoRoot, "cmd/zqk/agent")
	targets := make([]string, 0, len(allProd))
	for _, rel := range allProd {
		if cmdAgentWave1ExcludedBasenames[filepath.Base(rel)] {
			continue
		}
		targets = append(targets, rel)
	}
	sort.Strings(targets)
	return targets
}

// TestCmdAgentWave2FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-Wave-1 production .go file under cmd/zqk/agent and this regression test itself.
func TestCmdAgentWave2FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectCmdAgentWave2FinalTargets(t, repoRoot)
	if len(prodFiles) < cmdAgentWave2MinProdFiles {
		t.Fatalf("expected at least %d non-Wave-1 production .go files under cmd/zqk/agent, got %d", cmdAgentWave2MinProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, cmdAgentWave2FinalSelfRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdAgentWave2FinalZeroQAAST_OperationalDynamicProof dynamically audits all 21
// remediated Wave-2 production files in cmd/zqk/agent via absolute paths and verifies
// zero direct NewStorageContext/NewStorageFactory DI calls and intact CLI entrypoints.
func TestCmdAgentWave2FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := cmdAgentWave2FinalRemediatedFiles()
	if len(remediatedFiles) != 21 {
		t.Fatalf("expected 21 remediated Wave-2 files in cmd/zqk/agent, got %d", len(remediatedFiles))
	}

	absTargets := make([]string, 0, len(remediatedFiles))
	for _, rel := range remediatedFiles {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		absTargets = append(absTargets, absPath)
	}
	assertZeroBlockingASTFindingsForPaths(t, NewASTAuditor(), repoRoot, absTargets)

	expectedEntrypoints := map[string]bool{
		"NewBootCmd":              false,
		"AssembleBootDirective":   false,
		"NewEvaluateCmd":          false,
		"NewGuidingStepCmd":       false,
		"NewAgentHookCmd":         false,
		"LoadLoopGuardConfig":     false,
		"NewAgentNewCmd":          false,
		"NewNextCmd":              false,
		"NewOrchestrateCmd":       false,
		"NewPrepareContextCmd":    false,
		"AssemblePreparedContext": false,
		"NewSeatWorkerCmd":        false,
		"NewStatusCmd":            false,
		"NewSyncLoopCmd":          false,
		"NewSynthesizeSkillCmd":   false,
		"NewUsageCmd":             false,
	}

	fset := token.NewFileSet()
	for _, rel := range remediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		srcBytes, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		parsed, err := parser.ParseFile(fset, absPath, srcBytes, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		inspectCmdAgentWave2FileAST(t, rel, parsed, expectedEntrypoints)
	}

	for sym, seen := range expectedEntrypoints {
		if !seen {
			t.Errorf("expected CLI entrypoint or exported symbol %s not found across remediated cmd/zqk/agent Wave-2 files", sym)
		}
	}
}

func inspectCmdAgentWave2FileAST(t *testing.T, rel string, parsed *ast.File, expectedEntrypoints map[string]bool) {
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
			if node.Sel != nil && (node.Sel.Name == "NewStorageContext" || node.Sel.Name == "NewStorageFactory") {
				t.Errorf("forbidden direct %s reference in %s", node.Sel.Name, rel)
			}
		}
		return true
	})
}

// TestCmdAgentWave2FinalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic Go fixtures covering every blocking debt class eliminated from cmd/zqk/agent Wave 2.
func TestCmdAgentWave2FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_agent_w2_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package agentw2neg\n\nfunc flushOutput() error { return nil }\n\nfunc caller() {\n\t_ = flushOutput()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_agent_w2_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package agentw2neg\n\nfunc classify(mode string) string {\n\tif mode == \"docs\" {\n\t\treturn \"d\"\n\t} else if mode == \"admin\" {\n\t\treturn \"a\"\n\t} else {\n\t\treturn \"c\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_agent_w2_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package agentw2neg\n\nfunc readPrompt(args map[string]any) string {\n\tif val, ok := args[\"Prompt\"].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_agent_w2_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdAgentWave2OversizedLineCount),
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_agent_w2_neg_di_ctx.go",
			wantType: "di_violation",
			src:      "package agentw2neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "direct NewStorageFactory DI violation",
			fileName: "cmd_agent_w2_neg_di_factory.go",
			wantType: "di_violation",
			src:      "package agentw2neg\n\nimport (\n\t\"context\"\n\t\"github.com/zqk-os/zqk/pkg/storage\"\n)\n\nfunc badStorageFactory(ctx context.Context, root string) any {\n\tf, err := storage.NewStorageFactory(ctx, root)\n\tif err != nil {\n\t\treturn nil\n\t}\n\treturn f\n}\n",
		},
		{
			name:     "structural duplication anti-pattern",
			fileName: "cmd_agent_w2_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src: "package agentw2neg\n\n" +
				"func pollA(lines []string, cursor *int) bool {\n\tif len(lines) < *cursor {\n\t\t*cursor = 0\n\t}\n\tif len(lines) == *cursor {\n\t\treturn false\n\t}\n\treturn true\n}\n\n" +
				"func pollB(lines []string, cursor *int) bool {\n\tif len(lines) < *cursor {\n\t\t*cursor = 0\n\t}\n\tif len(lines) == *cursor {\n\t\treturn false\n\t}\n\treturn true\n}\n",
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
