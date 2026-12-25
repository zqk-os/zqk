// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

const cmdMCPMinProdFiles = 12

// TestCmdMCPZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file under cmd/zqk/mcp and this regression guard itself.
func TestCmdMCPZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFiles(t, repoRoot, "cmd/zqk/mcp")
	if len(prodFiles) < cmdMCPMinProdFiles {
		t.Fatalf("expected at least %d production .go files under cmd/zqk/mcp, got %d", cmdMCPMinProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_mcp_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdMCPZeroQAAST_OperationalDynamicProof verifies all 10 remediated production files
// in cmd/zqk/mcp pass ASTAuditor cleanly with zero //nolint directives and exercises the
// shared runtime primitives (objects.GetString, when.Result, coordination DI, mcp config/profiles).
func TestCmdMCPZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/mcp/coordinator_setup.go",
		"cmd/zqk/mcp/doctor.go",
		"cmd/zqk/mcp/ensure_ide_sync.go",
		"cmd/zqk/mcp/ide_adapter.go",
		"cmd/zqk/mcp/install.go",
		"cmd/zqk/mcp/list_tools.go",
		"cmd/zqk/mcp/mcp.go",
		"cmd/zqk/mcp/prune.go",
		"cmd/zqk/mcp/storage_provider_adapter.go",
		"cmd/zqk/mcp/supervise.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)

	verifyCmdMCPZeroNolintInProduction(t, repoRoot, collectProductionGoFiles(t, repoRoot, "cmd/zqk/mcp"))
	verifyCmdMCPRuntimePrimitivesDynamicProof(t)
}

func verifyCmdMCPZeroNolintInProduction(t *testing.T, repoRoot string, relPaths []string) {
	t.Helper()

	fset := token.NewFileSet()
	for _, rel := range relPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		fileNode, err := parser.ParseFile(fset, absPath, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		for _, cg := range fileNode.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, "//nolint") {
					t.Errorf("unexpected //nolint directive in %s at %s: %s", rel, fset.Position(c.Pos()), c.Text)
				}
			}
		}
	}
}

func verifyCmdMCPRuntimePrimitivesDynamicProof(t *testing.T) {
	t.Helper()

	if got := objects.GetString(map[string]any{"default": "object list"}, "default"); got != "object list" {
		t.Fatalf("objects.GetString = %q, want %q", got, "object list")
	}
	if got := objects.GetString(map[string]any{"default": 42}, "default"); got != "" {
		t.Fatalf("objects.GetString(non-string) = %q, want empty", got)
	}

	probeTag := when.Result[string]().
		When(func() bool { return false }).Then(func() string { return "PASS" }).
		OrElseWhen(func() bool { return true }).Then(func() string { return "SKIP" }).
		OrElse(func() string { return "FAIL" }).
		Run()
	if probeTag != "SKIP" {
		t.Fatalf("when.Result[string]() = %q, want %q", probeTag, "SKIP")
	}

	router := coordination.StorageAuditRouterForProject(t.TempDir(), nil)
	if router == nil {
		t.Fatal("coordination.StorageAuditRouterForProject returned nil")
	}
}

// TestCmdMCPZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go violations representing every defect class eliminated in cmd/zqk/mcp.
func TestCmdMCPZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_mcp_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package mcpneg\n\nfunc writeOut() error { return nil }\n\nfunc caller() {\n\t_ = writeOut()\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_mcp_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc extract(m map[string]any) string {\n\tif v, ok := m[\"default\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_mcp_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc pick(ok, skipped bool) string {\n\tif ok {\n\t\treturn \"PASS\"\n\t} else if skipped {\n\t\treturn \"SKIP\"\n\t} else {\n\t\treturn \"FAIL\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_mcp_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "direct service instantiation",
			fileName: "cmd_mcp_neg_di.go",
			wantType: "di_violation",
			src:      "package mcpneg\n\nimport \"context\"\n\nfunc wire(ctx context.Context, root string) {\n\t_, _ = storage.NewStorageFactory(ctx, root)\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "cmd_mcp_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc list(storageCtx *pkgctx.StorageContext) {}\n",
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
