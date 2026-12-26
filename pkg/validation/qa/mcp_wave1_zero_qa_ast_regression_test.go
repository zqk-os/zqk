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
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	mcpWave1SelfRelPath       = "pkg/validation/qa/mcp_wave1_zero_qa_ast_regression_test.go"
	mcpWave1OversizedLines    = 105
	mcpWave1MaxFuncLinesLimit = 100
)

func mcpWave1ProdRelPaths() []string {
	targets := []string{
		"pkg/mcp/logging_channel.go",
		"pkg/mcp/message_queue.go",
		"pkg/mcp/serve_coordinator.go",
		"pkg/mcp/server_handlers_auth.go",
		"pkg/mcp/server_init_helpers.go",
	}
	sort.Strings(targets)
	return targets
}

// TestMCPWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 5 pkg/mcp Root Wave 1 production files and this regression test itself.
func TestMCPWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := mcpWave1ProdRelPaths()

	auditTargets := make([]string, 0, len(prodTargets)+1)
	auditTargets = append(auditTargets, prodTargets...)
	auditTargets = append(auditTargets, mcpWave1SelfRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

func assertMCPWave1SymbolsAndBounds(t *testing.T, repoRoot string, expectedByFile map[string][]string) {
	t.Helper()

	fset := token.NewFileSet()
	for rel, requiredFuncs := range expectedByFile {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		parsed, err := parser.ParseFile(fset, absPath, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		found := make(map[string]bool, len(requiredFuncs))
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil {
				continue
			}
			found[fn.Name.Name] = true
			lineCount := fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line
			if lineCount > mcpWave1MaxFuncLinesLimit {
				t.Errorf("%s: function %s exceeds %d-line bound (%d lines)", rel, fn.Name.Name, mcpWave1MaxFuncLinesLimit, lineCount)
			}
		}
		for _, want := range requiredFuncs {
			if !found[want] {
				t.Errorf("%s: expected Wave 1 symbol %q to remain defined", rel, want)
			}
		}
	}
}

// TestMCPWave1ZeroQAAST_OperationalDynamicProof exercises live Wave 1 primitives
// (objects.GetString map extraction, logging.LogSwallowedError), verifies parsed
// Wave 1 symbol integrity and function complexity bounds, and runs live ASTAuditor
// checks across all 5 Wave 1 production files.
func TestMCPWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	// 1. Live map extraction primitive used across Wave 1 auth/init handlers
	clientInfo := map[string]any{
		"keystore_key_id": "KEY-001",
		"username":        "operator",
		"non_string":      42,
	}
	if got := objects.GetString(clientInfo, "keystore_key_id"); got != "KEY-001" {
		t.Fatalf("objects.GetString(keystore_key_id) = %q, want KEY-001", got)
	}
	if got := objects.GetString(clientInfo, "non_string"); got != "" {
		t.Fatalf("objects.GetString(non_string) = %q, want empty", got)
	}
	if got := objects.GetString(nil, "username"); got != "" {
		t.Fatalf("objects.GetString(nil) = %q, want empty", got)
	}

	// 2. Live swallowed-error observability helper used across Wave 1 lock/flush paths
	logging.LogSwallowedError(nil)
	logging.LogSwallowedError(errors.New("synthetic best-effort close error"))

	// 3. Live AST verification & symbol integrity across all 5 Wave 1 files
	repoRoot := filepath.Join("..", "..", "..")
	expectedSymbols := map[string][]string{
		"pkg/mcp/server_handlers_auth.go": {"createAuthenticationSession", "hasCredentials", "validateCredentialsAndResolveAccount"},
		"pkg/mcp/serve_coordinator.go":    {"ServeLoop", "handleIdleTimeout", "resetServerState"},
		"pkg/mcp/server_init_helpers.go":  {"handleAuthenticationFlow", "registerToolsAndResources", "finalizeInitialization"},
		"pkg/mcp/logging_channel.go":      {"SendLogMessage", "SendLogInfo", "SendLogError"},
		"pkg/mcp/message_queue.go":        {"NewMessageQueue", "writerLoop", "UpdateWriter"},
	}
	assertMCPWave1SymbolsAndBounds(t, repoRoot, expectedSymbols)

	auditor := NewASTAuditor()
	for _, rel := range mcpWave1ProdRelPaths() {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		src, readErr := fileutil.ReadFile(absPath)
		if readErr != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, readErr)
		}
		violations, auditErr := auditor.AuditSource(rel, src)
		if auditErr != nil {
			t.Fatalf("AuditSource(%s) failed: %v", rel, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("live AuditSource found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestMCPWave1ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// when presented with synthetic blocking violations across swallowed errors,
// long conditional chains, oversized functions, verbose map extraction, and duplication.
func TestMCPWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "mcp_wave1_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package mcpneg\n\nfunc flushWriter() error { return nil }\n\nfunc dropErr() {\n\t_ = flushWriter()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "mcp_wave1_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc routeAuth(kind string) string {\n\tif kind == \"pat\" {\n\t\treturn \"pat\"\n\t} else if kind == \"oauth\" {\n\t\treturn \"oauth\"\n\t} else {\n\t\treturn \"none\"\n\t}\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "mcp_wave1_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(mcpWave1OversizedLines),
		},
		{
			name:     "verbose map string extraction",
			fileName: "mcp_wave1_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package mcpneg\n\nfunc getCred(m map[string]any) string {\n\tif v, ok := m[\"token\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "mcp_wave1_neg_dup.go",
			wantType: ViolationTypeDuplication,
			src:      "package mcpneg\n\nfunc recordA(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 1\n\treturn c\n}\n\nfunc recordB(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 1\n\treturn c\n}\n",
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
