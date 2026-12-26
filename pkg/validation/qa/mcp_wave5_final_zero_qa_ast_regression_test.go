// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const mcpWave5FinalExpectedFileCount = 40

func mcpWave5FinalRemediatedFiles() []string {
	return []string{
		"pkg/mcp/agent_connection_account.go",
		"pkg/mcp/cli_bridge.go",
		"pkg/mcp/cli_bridge_command_execution.go",
		"pkg/mcp/client_event_context.go",
		"pkg/mcp/content_type_helpers.go",
		"pkg/mcp/graph_connection.go",
		"pkg/mcp/handler.go",
		"pkg/mcp/handlers_graph.go",
		"pkg/mcp/install.go",
		"pkg/mcp/mcp_metrics_router.go",
		"pkg/mcp/mcp_spec_storage_loader.go",
		"pkg/mcp/mtls_auth.go",
		"pkg/mcp/prompt_templates.go",
		"pkg/mcp/prompts.go",
		"pkg/mcp/proxy_forwarder.go",
		"pkg/mcp/query_index_source.go",
		"pkg/mcp/resources.go",
		"pkg/mcp/role_enforcement.go",
		"pkg/mcp/schema_handlers.go",
		"pkg/mcp/schema_resources.go",
		"pkg/mcp/server_handlers.go",
		"pkg/mcp/server_handlers_tools.go",
		"pkg/mcp/server_helpers.go",
		"pkg/mcp/session_lease.go",
		"pkg/mcp/spec_access_control.go",
		"pkg/mcp/stdio_account_auth.go",
		"pkg/mcp/sysproc_unix.go",
		"pkg/mcp/sysproc_windows.go",
		"pkg/mcp/tool_profiles.go",
		"pkg/mcp/tools.go",
		"pkg/mcp/tools_chat_responder.go",
		"pkg/mcp/tools_interactive_handlers.go",
		"pkg/mcp/tools_metrics.go",
		"pkg/mcp/tools_observer.go",
		"pkg/mcp/tools_reports.go",
		"pkg/mcp/tools_verification.go",
		"pkg/mcp/tools_workflow.go",
		"pkg/mcp/utils_command.go",
		"pkg/mcp/utils_path.go",
		"pkg/mcp/utils_security.go",
	}
}

// TestMCPWave5FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 40 remediated Wave 5 FINAL production files in pkg/mcp plus this test file.
func TestMCPWave5FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := mcpWave5FinalRemediatedFiles()
	if len(targets) != mcpWave5FinalExpectedFileCount {
		t.Fatalf("expected %d Wave 5 target files, got %d", mcpWave5FinalExpectedFileCount, len(targets))
	}

	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/mcp_wave5_final_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestMCPWave5FinalZeroQAAST_OperationalDynamicProof verifies parsed AST invariants across
// all 40 remediated Wave 5 pkg/mcp files (zero //nolint suppressions and presence of extracted
// helper declarations) and exercises the runtime primitives used by the remediations without
// importing pkg/mcp (preventing pkg/mcp -> pkg/validation/qa import cycles).
func TestMCPWave5FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditor := NewASTAuditor()
	declaredSymbols := collectMCPWave5DeclaredSymbols(t, auditor, repoRoot)

	requiredSymbols := []string{
		"resolveMIMETypeForFormat",
		"resolveMCPServerCommandAndEnv",
		"extractGraphIntArg",
		"enforceAccountRolesRule",
		"buildToolsCallErrorResponse",
		"checkBaseSecurityAccess",
		"completeInteractiveCLICreation",
		"formatToolsMetricsSection",
		"pollChatResponderEvent",
		"queryActiveItems",
		"resolveTraceWriterFunc",
		"discoverSubcommandsParallel",
		"extractPositionalSchemaProperties",
		"registerGraphTraversalTool",
		"logExpectedAgentProfile",
		"isObjectCreateOrUpdateCmd",
		"mcpQueryStorageContext",
		"interactiveSessionStore",
	}
	for _, sym := range requiredSymbols {
		if !declaredSymbols[sym] {
			t.Errorf("expected extracted Wave 5 helper/type symbol %q to exist in pkg/mcp", sym)
		}
	}

	verifyMCPWave5RuntimePrimitives(t)
}

func collectMCPWave5DeclaredSymbols(t *testing.T, auditor *ASTAuditor, repoRoot string) map[string]bool {
	t.Helper()

	fset := token.NewFileSet()
	declared := make(map[string]bool)
	for _, rel := range mcpWave5FinalRemediatedFiles() {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		srcBytes, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		if strings.Contains(string(srcBytes), "//nolint") {
			t.Errorf("unexpected //nolint directive in Wave 5 file %s", rel)
		}
		violations, err := auditor.AuditSource(absPath, srcBytes)
		if err != nil {
			t.Fatalf("AuditSource(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("blocking AST violation in %s: [%s/%s] %s", rel, v.Severity, v.Type, v.Message)
			}
		}
		parsed, err := parser.ParseFile(fset, absPath, srcBytes, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		recordFileDeclaredSymbols(parsed, declared)
	}
	return declared
}

func recordFileDeclaredSymbols(file *ast.File, declared map[string]bool) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name != nil {
				declared[d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name != nil {
					declared[ts.Name.Name] = true
				}
			}
		}
	}
}

func verifyMCPWave5RuntimePrimitives(t *testing.T) {
	t.Helper()

	payload := map[string]any{
		objects.FieldKeyFormat: "json",
		"non_string":           42,
	}
	if got := objects.GetString(payload, objects.FieldKeyFormat); got != "json" {
		t.Fatalf("objects.GetString(format) = %q, want %q", got, "json")
	}
	if got := objects.GetString(payload, "non_string"); got != "" {
		t.Fatalf("objects.GetString(non_string) = %q, want empty string", got)
	}
	if got := objects.GetString(nil, objects.FieldKeyFormat); got != "" {
		t.Fatalf("objects.GetString(nil) = %q, want empty string", got)
	}

	logging.LogSwallowedError(nil)
	logging.LogSwallowedError(errors.New("wave5 dynamic proof swallowed error"))

	if storageCtx := pkgctx.GetStorageContext(); storageCtx == nil {
		t.Fatalf("pkgctx.GetStorageContext() returned nil")
	}
}

// TestMCPWave5FinalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// across every violation category remediated in Wave 5 so the zero-debt guard cannot pass vacuously.
func TestMCPWave5FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "mcp_wave5_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package mcpneg\n\nfunc closeConn() error { return nil }\n\nfunc cleanup() {\n\t_ = closeConn()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "mcp_wave5_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc pickFormat(k int) string {\n\tif k == 1 {\n\t\treturn \"json\"\n\t} else if k == 2 {\n\t\treturn \"yaml\"\n\t} else {\n\t\treturn \"text\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "mcp_wave5_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc readFormat(m map[string]any) string {\n\tif v, ok := m[\"format\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"json\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "mcp_wave5_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "direct storage context instantiation",
			fileName: "mcp_wave5_neg_di_storage.go",
			wantType: "di_violation",
			src:      "package mcpneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc makeCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "concrete storage context parameter",
			fileName: "mcp_wave5_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc query(storageCtx *pkgctx.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "mcp_wave5_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src: "package mcpneg\n\n" +
				"func doA(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func doB(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
