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

const cmdSystemWave4RegressionTestRel = "pkg/validation/qa/cmd_system_wave4_zero_qa_ast_regression_test.go"

func cmdSystemWave4TargetFiles() []string {
	return []string{
		"cmd/zqk/system/check_async_baseline.go",
		"cmd/zqk/system/check_impl.go",
		"cmd/zqk/system/check_impl_audit_buffer.go",
		"cmd/zqk/system/check_incremental.go",
		"cmd/zqk/system/context_helpers.go",
		"cmd/zqk/system/policy_interrupts.go",
		"cmd/zqk/system/status_helpers.go",
		"cmd/zqk/system/system_check_pipeline.go",
	}
}

func cmdSystemWave4RepoRootAndTargets() (string, []string) {
	return filepath.Join("..", "..", ".."), cmdSystemWave4TargetFiles()
}

// TestCmdSystemWave4ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 8 Wave 4 hotspot files in cmd/zqk/system plus this regression guard.
func TestCmdSystemWave4ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot, targets := cmdSystemWave4RepoRootAndTargets()
	if len(targets) != 8 {
		t.Fatalf("expected 8 cmd/zqk/system Wave 4 hotspot files, got %d", len(targets))
	}

	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, cmdSystemWave4RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSystemWave4ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor on each
// of the 8 refactored cmd/zqk/system Wave 4 hotspot files via both AuditFile and AuditSource.
func TestCmdSystemWave4ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	repoRoot, targets := cmdSystemWave4RepoRootAndTargets()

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

// TestCmdSystemWave4ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains fail-closed
// on synthetic anti-patterns matching every remediated cmd/zqk/system Wave 4 finding class:
// swallowed errors, oversized functions, direct StorageFactory/StorageContext DI violations,
// verbose map string extraction, long conditional chains, and structural duplication.
func TestCmdSystemWave4ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_sys_w4_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package negsysw4\n\nfunc stopValidator() error { return nil }\n\nfunc teardown() {\n\t_ = stopValidator()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_sys_w4_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "direct NewStorageFactory DI violation",
			fileName: "cmd_sys_w4_neg_di_factory.go",
			wantType: "di_violation",
			src:      "package negsysw4\n\nimport \"storage\"\n\nfunc openFactory() {\n\t_, err := storage.NewStorageFactory(nil, \".\")\n\t_ = err\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_sys_w4_neg_di_ctx.go",
			wantType: "di_violation",
			src:      "package negsysw4\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc defaultCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "verbose map string extraction",
			fileName: "cmd_sys_w4_neg_verbose_map.go",
			wantType: "abstraction_violation",
			src:      "package negsysw4\n\nfunc statusMsg(m map[string]any) string {\n\tif s, ok := m[\"message\"].(string); ok && s != \"\" {\n\t\treturn s\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_sys_w4_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package negsysw4\n\nfunc healthLabel(state string) string {\n\tif state == \"critical\" {\n\t\treturn \"bad\"\n\t} else if state == \"warning\" {\n\t\treturn \"warn\"\n\t} else {\n\t\treturn \"ok\"\n\t}\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "cmd_sys_w4_neg_duplication.go",
			wantType: "duplication_anti_pattern",
			src:      "package negsysw4\n\nfunc firstLock(k string) (string, bool) {\n\tv := k\n\tif v == \"\" {\n\t\tv = \"default\"\n\t}\n\tif v == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn v, true\n}\n\nfunc secondLock(k string) (string, bool) {\n\tv := k\n\tif v == \"\" {\n\t\tv = \"default\"\n\t}\n\tif v == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn v, true\n}\n",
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
