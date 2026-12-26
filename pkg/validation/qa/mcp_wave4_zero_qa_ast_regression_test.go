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

const mcpWave4RegressionTestRel = "pkg/validation/qa/mcp_wave4_zero_qa_ast_regression_test.go"

func mcpWave4TargetFiles() []string {
	return []string{
		"pkg/mcp/async_handler.go",
		"pkg/mcp/async_helpers.go",
		"pkg/mcp/client.go",
		"pkg/mcp/locking_helpers.go",
		"pkg/mcp/mcp_event_subscriber.go",
		"pkg/mcp/mcp_metrics.go",
		"pkg/mcp/role_aware_prompts.go",
		"pkg/mcp/role_guidance.go",
		"pkg/mcp/server_errors.go",
		"pkg/mcp/server_handlers_notifications.go",
		"pkg/mcp/server_lifecycle.go",
		"pkg/mcp/server_messaging.go",
		"pkg/mcp/server_trace.go",
		"pkg/mcp/shutdown_hooks.go",
	}
}

func mcpWave4RepoRootAndTargets() (string, []string) {
	return filepath.Join("..", "..", ".."), mcpWave4TargetFiles()
}

// TestMCPWave4ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 14 Wave 4 hotspot files in pkg/mcp plus this regression guard.
func TestMCPWave4ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot, targets := mcpWave4RepoRootAndTargets()
	if len(targets) != 14 {
		t.Fatalf("expected 14 pkg/mcp Wave 4 hotspot files, got %d", len(targets))
	}

	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, mcpWave4RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestMCPWave4ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor on each
// of the 14 refactored pkg/mcp Wave 4 hotspot files via both AuditFile and AuditSource.
func TestMCPWave4ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	repoRoot, targets := mcpWave4RepoRootAndTargets()

	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)

		raw, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		violations, err := auditor.AuditSource(rel, string(raw))
		if err != nil {
			t.Fatalf("AuditSource(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("%s:%d: unexpected blocking AST finding: %s (%s)", rel, v.Pos.Line, v.Message, v.Type)
			}
		}
	}
}

// TestMCPWave4ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains fail-closed
// on synthetic anti-patterns representative of pkg/mcp Wave 4 debt classes:
// swallowed errors, oversized functions, duplicated statements, verbose map type assertions,
// direct NewStorageContext DI violations, and long conditional chains.
func TestMCPWave4ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "mcp_wave4_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc flushWriter() error { return nil }\n\nfunc dropErr() {\n\t_ = flushWriter()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "mcp_wave4_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "duplicated statements",
			fileName: "mcp_wave4_neg_duplication.go",
			wantType: "duplication_anti_pattern",
			src:      "package neg\n\nfunc copyA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc copyB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "mcp_wave4_neg_verbose_map.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc readStderr(m map[string]any) string {\n\tif s, ok := m[\"stderr\"].(string); ok && s != \"\" {\n\t\treturn s\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "mcp_wave4_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "mcp_wave4_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(p string) int {\n\tif p == \"read\" {\n\t\treturn 1\n\t} else if p == \"write\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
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
