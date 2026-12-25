// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdSystemWave7ExpectedCount    = 16
	cmdSystemWave7RegressionRel    = "pkg/validation/qa/cmd_system_wave7_zero_qa_ast_regression_test.go"
	cmdSystemWave7OversizedLineCap = 108
)

var cmdSystemWave7RemediatedRelPaths = []string{
	"cmd/zqk/system/aggregate_audit_helpers.go",
	"cmd/zqk/system/align.go",
	"cmd/zqk/system/ambient_daemon.go",
	"cmd/zqk/system/async_check.go",
	"cmd/zqk/system/check_fast_contract.go",
	"cmd/zqk/system/check_guidance.go",
	"cmd/zqk/system/check_instance_validation_helpers.go",
	"cmd/zqk/system/check_object_helpers.go",
	"cmd/zqk/system/data_cells.go",
	"cmd/zqk/system/fix_command_resolver_example.go",
	"cmd/zqk/system/integrity_check_cas.go",
	"cmd/zqk/system/reminders.go",
	"cmd/zqk/system/spec_origination.go",
	"cmd/zqk/system/state_commit.go",
	"cmd/zqk/system/sync.go",
	"cmd/zqk/system/validate.go",
}

func cmdSystemWave7RepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdSystemWave7ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 16 Wave 7 production files in cmd/zqk/system and this regression test.
func TestCmdSystemWave7ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	if len(cmdSystemWave7RemediatedRelPaths) != cmdSystemWave7ExpectedCount {
		t.Fatalf("expected %d Wave 7 rel paths, got %d", cmdSystemWave7ExpectedCount, len(cmdSystemWave7RemediatedRelPaths))
	}

	repoRoot := cmdSystemWave7RepoRoot(t)
	targets := append([]string(nil), cmdSystemWave7RemediatedRelPaths...)
	targets = append(targets, cmdSystemWave7RegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdSystemWave7ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor.AuditFile
// on every remediated Wave 7 file in cmd/zqk/system and asserts zero blocking findings.
func TestCmdSystemWave7ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave7RepoRoot(t)
	auditor := NewASTAuditor()
	for _, rel := range cmdSystemWave7RemediatedRelPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unexpected blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestCmdSystemWave7ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures covering swallowed errors, oversized functions, direct storage
// instantiation, long conditional chains, and verbose map type assertions.
func TestCmdSystemWave7ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_system_wave7_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package systemneg\n\nfunc syncOut() error { return nil }\n\nfunc dropErr() {\n\t_ = syncOut()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_system_wave7_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave7OversizedLineCap),
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "cmd_system_wave7_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package systemneg\n\nimport \"context\"\n\nfunc openFactory(ctx context.Context, root string, storage any) any {\n\treturn storage.NewStorageFactory(ctx, root)\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_system_wave7_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package systemneg\n\nfunc pickTarget(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "cmd_system_wave7_neg_verbose_map_assert.go",
			wantType: "abstraction_violation",
			src:      "package systemneg\n\nfunc extractID(m map[string]any) string {\n\tif v, ok := m[\"id\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteStandardFile(fixturePath, []byte(tc.src)); err != nil {
				t.Fatalf("WriteStandardFile(%s) failed: %v", fixturePath, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
			}
			for _, v := range violations {
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
