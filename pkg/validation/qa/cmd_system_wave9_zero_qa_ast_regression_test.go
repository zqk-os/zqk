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
	cmdSystemWave9ExpectedCount    = 30
	cmdSystemWave9RegressionRel    = "pkg/validation/qa/cmd_system_wave9_zero_qa_ast_regression_test.go"
	cmdSystemWave9OversizedLineCap = 108
)

var cmdSystemWave9RemediatedRelPaths = []string{
	"cmd/zqk/system/aggregate_change_journal_pipeline.go",
	"cmd/zqk/system/auto_fix_helpers_integrity.go",
	"cmd/zqk/system/auto_fix_helpers_types_init.go",
	"cmd/zqk/system/auto_fix_scheduler_batch.go",
	"cmd/zqk/system/cache_audit_pipeline.go",
	"cmd/zqk/system/check_impl_helpers.go",
	"cmd/zqk/system/check_kind_helpers.go",
	"cmd/zqk/system/check_object_draft_plane.go",
	"cmd/zqk/system/check_orphaned_files.go",
	"cmd/zqk/system/compact_stream_state.go",
	"cmd/zqk/system/fix_command_helpers.go",
	"cmd/zqk/system/generate_agent_configs.go",
	"cmd/zqk/system/git_analyze_helpers.go",
	"cmd/zqk/system/init_default_policies.go",
	"cmd/zqk/system/kernel_integrity.go",
	"cmd/zqk/system/kernel_integrity_compose.go",
	"cmd/zqk/system/metrics_feed.go",
	"cmd/zqk/system/object_hygiene_scan.go",
	"cmd/zqk/system/path_cache_pipeline.go",
	"cmd/zqk/system/repair_cas_corruption_pipeline.go",
	"cmd/zqk/system/repair_yaml.go",
	"cmd/zqk/system/show_validation_progress_types_init.go",
	"cmd/zqk/system/shutdown.go",
	"cmd/zqk/system/spec_auto_fixer_main.go",
	"cmd/zqk/system/state_diff.go",
	"cmd/zqk/system/state_restore.go",
	"cmd/zqk/system/synthesize.go",
	"cmd/zqk/system/telemetry.go",
	"cmd/zqk/system/update_specs.go",
	"cmd/zqk/system/wave9_helpers.go",
}

func cmdSystemWave9RepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdSystemWave9ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 29 Wave 9 production files in cmd/zqk/system, wave9_helpers.go,
// and this regression test itself.
func TestCmdSystemWave9ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	if len(cmdSystemWave9RemediatedRelPaths) != cmdSystemWave9ExpectedCount {
		t.Fatalf("expected %d Wave 9 rel paths, got %d", cmdSystemWave9ExpectedCount, len(cmdSystemWave9RemediatedRelPaths))
	}

	repoRoot := cmdSystemWave9RepoRoot(t)
	targets := append([]string(nil), cmdSystemWave9RemediatedRelPaths...)
	targets = append(targets, cmdSystemWave9RegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdSystemWave9ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor.AuditFile
// on every remediated Wave 9 file in cmd/zqk/system and asserts zero blocking findings.
func TestCmdSystemWave9ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave9RepoRoot(t)
	auditor := NewASTAuditor()
	for _, rel := range cmdSystemWave9RemediatedRelPaths {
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

// TestCmdSystemWave9ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures covering every violation class eliminated in Wave 9.
func TestCmdSystemWave9ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_system_wave9_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package syswave9neg\n\nfunc runOp() error { return nil }\n\nfunc dropErr() {\n\t_ = runOp()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_system_wave9_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave9OversizedLineCap),
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "cmd_system_wave9_neg_di_storage.go",
			wantType: "di_violation",
			src:      "package syswave9neg\n\nimport \"context\"\n\nfunc openFactory(ctx context.Context, root string, storage any) any {\n\treturn storage.NewStorageFactory(ctx, root)\n}\n",
		},
		{
			name:     "direct manager instantiation DI violation",
			fileName: "cmd_system_wave9_neg_di_manager.go",
			wantType: "di_violation",
			src:      "package syswave9neg\n\nfunc openMgr(service any) any {\n\treturn service.NewManager()\n}\n",
		},
		{
			name:     "concrete storage pointer parameter abstraction violation",
			fileName: "cmd_system_wave9_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package syswave9neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc inspectCAS(cas *storage.ContentAddressableStorage) bool {\n\treturn cas != nil\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_system_wave9_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package syswave9neg\n\nfunc pickBranch(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "cmd_system_wave9_neg_verbose_map_assert.go",
			wantType: "abstraction_violation",
			src:      "package syswave9neg\n\nfunc extractID(m map[string]any) string {\n\tif v, ok := m[\"id\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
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
