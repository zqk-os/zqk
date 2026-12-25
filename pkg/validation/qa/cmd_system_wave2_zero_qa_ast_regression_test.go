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

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdSystemWave2RegressionRel   = "pkg/validation/qa/cmd_system_wave2_zero_qa_ast_regression_test.go"
	cmdSystemWave2OversizedFunc   = 110
	cmdSystemWave2CleanSourceSpec = `package cleanwave2

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func readFlagsAndOpenCAS(cmd *cobra.Command, accountsDir, cfgPath string) (string, error) {
	var flags clipkg.FlagBag
	name := flags.String(cmd, "project-name")
	if err := flags.Err(); err != nil {
		return "", err
	}
	cas := storage.OpenContentAddressableStorage(accountsDir, objects.KindAccount)
	if cas == nil {
		logging.LogSwallowedError(nil)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte(name)); err != nil {
		return "", err
	}
	return name, nil
}
`
)

var cmdSystemWave2Hotspots = []string{
	"cmd/zqk/system/check_impl_output.go",
	"cmd/zqk/system/evolve.go",
	"cmd/zqk/system/init.go",
	"cmd/zqk/system/update_specs_helpers.go",
}

func cmdSystemWave2RepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdSystemWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 4 cmd/zqk/system Wave 2 hotspot files and this regression test itself.
func TestCmdSystemWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave2RepoRoot(t)
	targets := append([]string(nil), cmdSystemWave2Hotspots...)
	targets = append(targets, cmdSystemWave2RegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdSystemWave2ZeroQAAST_OperationalDynamicProof audits all 4 remediated Wave 2
// production files in cmd/zqk/system, verifying zero //nolint suppressions, zero direct
// NewContentAddressableStorage instantiations, intact entrypoints, and clean refactored idioms.
func TestCmdSystemWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave2RepoRoot(t)
	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, cmdSystemWave2Hotspots)

	expectedEntrypoints := map[string]bool{
		"NewEvolveCmd":                  false,
		"NewInitCmd":                    false,
		"PrepareCompactCheckOutputData": false,
		"EvaluateSystemCheckPristine":   false,
		"parseUpdateSpecsFlags":         false,
	}

	fset := token.NewFileSet()
	for _, rel := range cmdSystemWave2Hotspots {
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
		inspectCmdSystemWave2FileAST(t, rel, parsed, expectedEntrypoints)
	}

	for sym, seen := range expectedEntrypoints {
		if !seen {
			t.Errorf("expected entrypoint %s not found across cmd/zqk/system Wave 2 files", sym)
		}
	}

	violations, err := auditor.AuditSource("clean_wave2.go", cmdSystemWave2CleanSourceSpec)
	if err != nil {
		t.Fatalf("AuditSource(clean_wave2.go) failed: %v", err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Fatalf("expected zero blocking violations for clean Wave 2 idioms, got %+v", violations)
		}
	}
}

func inspectCmdSystemWave2FileAST(t *testing.T, rel string, parsed *ast.File, expectedEntrypoints map[string]bool) {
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
			if node.Sel != nil && node.Sel.Name == "NewContentAddressableStorage" {
				t.Errorf("forbidden direct NewContentAddressableStorage call in %s", rel)
			}
		}
		return true
	})
}

// TestCmdSystemWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures matching every violation class eliminated in cmd/zqk/system Wave 2.
func TestCmdSystemWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_system_w2_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package systemw2neg\n\nfunc runCheck() error { return nil }\n\nfunc caller() {\n\t_ = runCheck()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_system_w2_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave2OversizedFunc),
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_system_w2_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package systemw2neg\n\nfunc tierLabel(tier int) string {\n\tif tier == 1 {\n\t\treturn \"blocking\"\n\t} else if tier == 2 {\n\t\treturn \"warning\"\n\t} else {\n\t\treturn \"info\"\n\t}\n}\n",
		},
		{
			name:     "direct NewContentAddressableStorage DI violation",
			fileName: "cmd_system_w2_neg_di.go",
			wantType: "di_violation",
			src:      "package systemw2neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage/filecas\"\n\nfunc openAccountsCAS(dir, kind string) any {\n\treturn filecas.NewContentAddressableStorage(dir, kind)\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			violations, err := auditor.AuditSource(tc.fileName, tc.src)
			if err != nil {
				t.Fatalf("AuditSource(%s) failed: %v", tc.fileName, err)
			}
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
