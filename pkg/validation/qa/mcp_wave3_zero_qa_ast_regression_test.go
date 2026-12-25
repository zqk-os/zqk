// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const mcpWave3QAExpectedFileCount = 8

func mcpWave3QATargetFiles() []string {
	return []string{
		"pkg/mcp/event_emitter.go",
		"pkg/mcp/mcp_interface_adapter.go",
		"pkg/mcp/message_processor.go",
		"pkg/mcp/process_group_manager.go",
		"pkg/mcp/server.go",
		"pkg/mcp/server_registration.go",
		"pkg/mcp/tools_common.go",
		"pkg/mcp/tools_core_surface.go",
	}
}

// TestMCPWave3ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 8 Wave 3 pkg/mcp hotspot files and this regression test itself.
func TestMCPWave3ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), mcpWave3QATargetFiles()...)
	auditTargets = append(auditTargets, "pkg/validation/qa/mcp_wave3_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestMCPWave3ZeroQAAST_OperationalDynamicProof runs live ASTAuditor verification
// against every Wave 3 pkg/mcp production file via absolute path and confirms
// no //nolint:errcheck suppressions remain in the remediated files.
func TestMCPWave3ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := mcpWave3QATargetFiles()
	if len(targets) != mcpWave3QAExpectedFileCount {
		t.Fatalf("expected %d Wave 3 pkg/mcp target files, got %d", mcpWave3QAExpectedFileCount, len(targets))
	}

	auditor := NewASTAuditor()
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)

		raw, readErr := fileutil.ReadFile(absPath)
		if readErr != nil {
			t.Fatalf("fileutil.ReadFile(%s) failed: %v", rel, readErr)
		}
		if strings.Contains(string(raw), "//nolint:errcheck") {
			t.Errorf("remediated Wave 3 file %s must not contain //nolint:errcheck suppression", rel)
		}
	}
}

func mcpWave3QAAssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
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

// TestMCPWave3ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic anti-patterns representing every Wave 3 finding category: swallowed
// errors, oversized functions, verbose map extractions, and duplicated blocks.
func TestMCPWave3ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc runLock() error { return nil }\n\nfunc update() {\n\t_ = runLock()\n}\n"
		mcpWave3QAAssertSyntheticFinding(t, auditor, "mcp_wave3_neg_swallow.go", "error_handling_debt", src)
	})
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		mcpWave3QAAssertSyntheticFinding(t, auditor, "mcp_wave3_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(105))
	})
	t.Run("verbose map extraction", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc copyKind(dst, args map[string]any) {\n\tif kind, ok := args[\"kind\"].(string); ok && kind != \"\" {\n\t\tdst[\"kind\"] = kind\n\t}\n}\n"
		mcpWave3QAAssertSyntheticFinding(t, auditor, "mcp_wave3_neg_map_extract.go", "abstraction_violation", src)
	})
	t.Run("duplicated statement block", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc snapA(m map[string]int) []int {\n\tout := make([]int, 0, len(m))\n\tfor _, v := range m {\n\t\tout = append(out, v)\n\t}\n\treturn out\n}\n\nfunc snapB(m map[string]int) []int {\n\tout := make([]int, 0, len(m))\n\tfor _, v := range m {\n\t\tout = append(out, v)\n\t}\n\treturn out\n}\n"
		mcpWave3QAAssertSyntheticFinding(t, auditor, "mcp_wave3_neg_dup.go", "duplication_anti_pattern", src)
	})
}
