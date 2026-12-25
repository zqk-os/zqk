// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func mcpWave2QARepoRoot() string {
	return filepath.Join("..", "..", "..")
}

func mcpWave2ProductionRelPaths() []string {
	return []string{
		"pkg/mcp/permission_cache.go",
		"pkg/mcp/client_metrics.go",
		"pkg/mcp/doctor.go",
		"pkg/mcp/server_tool_execution.go",
		"pkg/mcp/tools_sandbox.go",
		"pkg/mcp/server_handlers_list.go",
	}
}

// TestMCPWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 6 pkg/mcp Root Wave 2 files and this regression test file itself.
func TestMCPWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	targets := append([]string(nil), mcpWave2ProductionRelPaths()...)
	targets = append(targets, "pkg/validation/qa/mcp_wave2_zero_qa_ast_regression_test.go")

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), mcpWave2QARepoRoot(), targets)
}

// TestMCPWave2ZeroQAAST_OperationalDynamicProof exercises live ASTAuditor file and source
// auditing across all 6 pkg/mcp Root Wave 2 files and verifies zero new //nolint suppressions
// were introduced on remediated error-handling or complexity paths.
func TestMCPWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := mcpWave2QARepoRoot()
	auditor := NewASTAuditor()
	targets := mcpWave2ProductionRelPaths()
	if len(targets) != 6 {
		t.Fatalf("expected 6 pkg/mcp Root Wave 2 files, got %d", len(targets))
	}

	for _, rel := range targets {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)

		raw, err := fileutil.ReadFile(absPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, err)
		}
		src := string(raw)
		if strings.Contains(src, "//nolint:errcheck") || strings.Contains(src, "//nolint:gocyclo") {
			t.Errorf("unexpected //nolint:errcheck or //nolint:gocyclo suppression in %s", rel)
		}

		violations, err := auditor.AuditSource(rel, src)
		if err != nil {
			t.Fatalf("AuditSource(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding via AuditSource in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func assertMCPWave2SyntheticBlockingFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
	t.Helper()

	violations, err := auditor.AuditSource(fileName, src)
	if err != nil {
		t.Fatalf("AuditSource(%s) failed: %v", fileName, err)
	}
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking %s finding for %s, got %+v", wantType, fileName, violations)
}

// TestMCPWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic swallowed errors, long conditional chains, oversized functions, and direct
// NewStorageContext DI violations so the Wave 2 guard cannot pass vacuously.
func TestMCPWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		src := "package mcpneg\n\nfunc saveMetrics() error { return nil }\n\nfunc dropErr() {\n\t_ = saveMetrics()\n}\n"
		assertMCPWave2SyntheticBlockingFinding(t, auditor, "mcp_wave2_neg_swallow.go", "error_handling_debt", src)
	})
	t.Run("long conditional chain", func(t *testing.T) {
		t.Parallel()
		src := "package mcpneg\n\nfunc classify(host string) int {\n\tif host == \"claude\" {\n\t\treturn 1\n\t} else if host == \"cursor\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n"
		assertMCPWave2SyntheticBlockingFinding(t, auditor, "mcp_wave2_neg_chain.go", "abstraction_violation", src)
	})
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		assertMCPWave2SyntheticBlockingFinding(t, auditor, "mcp_wave2_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(110))
	})
	t.Run("direct NewStorageContext DI violation", func(t *testing.T) {
		t.Parallel()
		src := "package mcpneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n"
		assertMCPWave2SyntheticBlockingFinding(t, auditor, "mcp_wave2_neg_di.go", "di_violation", src)
	})
}
