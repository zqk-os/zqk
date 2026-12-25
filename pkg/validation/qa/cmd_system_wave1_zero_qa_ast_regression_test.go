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
	cmdSystemWave1RegressionRel      = "pkg/validation/qa/cmd_system_wave1_zero_qa_ast_regression_test.go"
	cmdSystemWave1OversizedLineCount = 105
	cmdSystemWave1CleanSourceSpec    = `package cleansystemwave1

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

var cleanStorageProvider = storage.NewStorageFactory

func readWave1Flags(cmd *cobra.Command) (string, error) {
	var flags clipkg.FlagBag
	root := flags.String(cmd, "project-root")
	if err := flags.Err(); err != nil {
		return "", err
	}
	return root, nil
}

func writeWave1Out(out io.Writer, msg string) {
	if out == nil {
		return
	}
	if _, err := fmt.Fprintf(out, "%s\n", msg); err != nil {
		logging.LogSwallowedError(err)
	}
}

func openWave1Storage(ctx context.Context, root string) (storage.ObjectStorageProvider, error) {
	sf, err := cleanStorageProvider(ctx, root)
	if err != nil {
		return nil, err
	}
	return sf.GetStorage(), nil
}
`
)

var cmdSystemWave1ProdRelPaths = []string{
	"cmd/zqk/system/auto_fix_batch_cmd.go",
	"cmd/zqk/system/snapshot_scenario_run_helpers.go",
}

func cmdSystemWave1RepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdSystemWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// and zero //nolint suppressions across both cmd/zqk/system Wave 1 hotspot files and this
// regression test itself.
func TestCmdSystemWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave1RepoRoot(t)
	auditTargets := append([]string(nil), cmdSystemWave1ProdRelPaths...)
	auditTargets = append(auditTargets, cmdSystemWave1RegressionRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)

	fset := token.NewFileSet()
	for _, rel := range cmdSystemWave1ProdRelPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		parsed, err := parser.ParseFile(fset, absPath, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		for _, cg := range parsed.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, "//nolint") {
					t.Errorf("unexpected //nolint directive in %s at %s: %s", rel, fset.Position(c.Pos()), c.Text)
				}
			}
		}
	}
}

// TestCmdSystemWave1ZeroQAAST_OperationalDynamicProof dynamically audits the Wave 1
// hotspot files, verifies all expected entrypoints remain present, confirms zero direct
// NewStorageFactory/NewProxyStorage/NewSnapshotManager/NewTransactionalStorageWrapper calls
// inside function bodies, and verifies ASTAuditor accepts the remediated idioms.
func TestCmdSystemWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave1RepoRoot(t)
	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, cmdSystemWave1ProdRelPaths)

	expectedSymbols := map[string]bool{
		"parseSnapshotScenarioFlags":       false,
		"setupSnapshotStorage":             false,
		"createCompressedSnapshot":         false,
		"NewAutoFixProcessPendingCmd":      false,
		"NewAutoFixBatchCmd":               false,
		"NewAutoFixBatchProcessor":         false,
		"ProcessBatch":                     false,
		"acquireExclusiveAutoFixCheckLock": false,
	}

	fset := token.NewFileSet()
	for _, rel := range cmdSystemWave1ProdRelPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		parsed, err := parser.ParseFile(fset, absPath, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		inspectCmdSystemWave1AST(t, fset, rel, parsed, expectedSymbols)
	}

	for sym, seen := range expectedSymbols {
		if !seen {
			t.Errorf("expected symbol %s not found across cmd/zqk/system Wave 1 files", sym)
		}
	}

	violations, err := auditor.AuditSource("clean_system_wave1.go", cmdSystemWave1CleanSourceSpec)
	if err != nil {
		t.Fatalf("AuditSource(clean_system_wave1.go) failed: %v", err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Fatalf("expected zero blocking violations for clean Wave 1 idioms, got %+v", violations)
		}
	}
}

func inspectCmdSystemWave1AST(t *testing.T, fset *token.FileSet, rel string, parsed *ast.File, expectedSymbols map[string]bool) {
	t.Helper()

	forbiddenDirectCalls := map[string]bool{
		"NewStorageFactory":              true,
		"NewProxyStorage":                true,
		"NewSnapshotManager":             true,
		"NewTransactionalStorageWrapper": true,
	}

	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}
		if _, wanted := expectedSymbols[fn.Name.Name]; wanted {
			expectedSymbols[fn.Name.Name] = true
		}
		if fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel == nil {
				return true
			}
			if forbiddenDirectCalls[sel.Sel.Name] {
				t.Errorf("unexpected direct %s call in %s at %s", sel.Sel.Name, rel, fset.Position(call.Pos()))
			}
			return true
		})
	}
}

// TestCmdSystemWave1ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed on
// synthetic anti-pattern fixtures matching every violation class eliminated in Wave 1.
func TestCmdSystemWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_sys_w1_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nimport \"fmt\"\n\nfunc writeLine() {\n\t_, _ = fmt.Fprintf(nil, \"hi\")\n}\n",
		},
		{
			name:     "direct NewStorageFactory DI violation",
			fileName: "cmd_sys_w1_neg_factory.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openFactory() (any, error) {\n\treturn storage.NewStorageFactory(nil, \".\")\n}\n",
		},
		{
			name:     "direct NewSnapshotManager DI violation",
			fileName: "cmd_sys_w1_neg_snapshot_mgr.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openMgr() any {\n\treturn storage.NewSnapshotManager(nil, nil, nil, \".\")\n}\n",
		},
		{
			name:     "direct NewTransactionalStorageWrapper DI violation",
			fileName: "cmd_sys_w1_neg_tx_wrapper.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openTx() (any, error) {\n\treturn storage.NewTransactionalStorageWrapper(nil, nil)\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_sys_w1_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave1OversizedLineCount),
		},
		{
			name:     "concrete transactional storage parameter",
			fileName: "cmd_sys_w1_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc runChunk(tx *storage.TransactionalStorageWrapper) bool {\n\treturn tx != nil\n}\n",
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
