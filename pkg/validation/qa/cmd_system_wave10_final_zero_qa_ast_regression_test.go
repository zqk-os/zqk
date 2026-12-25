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
	cmdSystemWave10FinalExpectedCount    = 76
	cmdSystemWave10FinalRegressionRel    = "pkg/validation/qa/cmd_system_wave10_final_zero_qa_ast_regression_test.go"
	cmdSystemWave10FinalOversizedLineCap = 108
)

var cmdSystemWave10FinalRemediatedRelPaths = []string{
	"cmd/zqk/system/aggregate_change_journal.go",
	"cmd/zqk/system/align_helpers.go",
	"cmd/zqk/system/auto_fix_coordination.go",
	"cmd/zqk/system/auto_fix_helpers_hash_fixing.go",
	"cmd/zqk/system/autofix_pending_prune.go",
	"cmd/zqk/system/check.go",
	"cmd/zqk/system/check_cache_freshness.go",
	"cmd/zqk/system/check_impl_hash.go",
	"cmd/zqk/system/check_impl_validators.go",
	"cmd/zqk/system/check_notify.go",
	"cmd/zqk/system/check_reverse_ref_orphans.go",
	"cmd/zqk/system/check_scope_discovery.go",
	"cmd/zqk/system/cleanup_duplicates_helpers.go",
	"cmd/zqk/system/compact_journal.go",
	"cmd/zqk/system/compact_wal.go",
	"cmd/zqk/system/data_cells_metrics.go",
	"cmd/zqk/system/deadline_wake.go",
	"cmd/zqk/system/discover_objects_helpers.go",
	"cmd/zqk/system/emergency_manager.go",
	"cmd/zqk/system/feature_flags.go",
	"cmd/zqk/system/field_resolver.go",
	"cmd/zqk/system/file_lock_metrics.go",
	"cmd/zqk/system/fix_command_executor_sync.go",
	"cmd/zqk/system/fix_hash_mismatches.go",
	"cmd/zqk/system/fswatcher_daemon.go",
	"cmd/zqk/system/generate_api_builders.go",
	"cmd/zqk/system/generate_pipeline_outcome_keys.go",
	"cmd/zqk/system/git.go",
	"cmd/zqk/system/git_query_commit.go",
	"cmd/zqk/system/hash_mismatch_fix_coordination.go",
	"cmd/zqk/system/health_data.go",
	"cmd/zqk/system/hierarchical_fix_batch.go",
	"cmd/zqk/system/host_daemons.go",
	"cmd/zqk/system/id_queue_coordination.go",
	"cmd/zqk/system/init_default_agent_seating.go",
	"cmd/zqk/system/init_default_prompt_templates.go",
	"cmd/zqk/system/init_helpers.go",
	"cmd/zqk/system/init_isolation.go",
	"cmd/zqk/system/init_maintenance_verify.go",
	"cmd/zqk/system/init_progress.go",
	"cmd/zqk/system/init_snapshot_helpers.go",
	"cmd/zqk/system/init_starter_graph.go",
	"cmd/zqk/system/interrupt_inbox.go",
	"cmd/zqk/system/materialize_agent_chat_channel.go",
	"cmd/zqk/system/metrics_llm.go",
	"cmd/zqk/system/orchestrate_batch.go",
	"cmd/zqk/system/prepare_onboarding.go",
	"cmd/zqk/system/quarantine_report.go",
	"cmd/zqk/system/repair_cas_corruption.go",
	"cmd/zqk/system/repair_yaml_pipeline.go",
	"cmd/zqk/system/retention_tolerance.go",
	"cmd/zqk/system/seed_questions.go",
	"cmd/zqk/system/semantic_bridge_daemon.go",
	"cmd/zqk/system/show_validation_progress_timeout.go",
	"cmd/zqk/system/sign.go",
	"cmd/zqk/system/snapshot_expand.go",
	"cmd/zqk/system/snapshot_scenario_impl.go",
	"cmd/zqk/system/snapshot_scenario_impl_helpers.go",
	"cmd/zqk/system/snapshot_verify_helpers.go",
	"cmd/zqk/system/spec_auto_fixer_coercion.go",
	"cmd/zqk/system/spec_writer.go",
	"cmd/zqk/system/spec_writer_field_ops.go",
	"cmd/zqk/system/start.go",
	"cmd/zqk/system/start_here.go",
	"cmd/zqk/system/starter_remove.go",
	"cmd/zqk/system/status.go",
	"cmd/zqk/system/sync_cas_index.go",
	"cmd/zqk/system/sync_specs.go",
	"cmd/zqk/system/system.go",
	"cmd/zqk/system/tde_bash.go",
	"cmd/zqk/system/truth_sentinel.go",
	"cmd/zqk/system/update_mutation_metrics.go",
	"cmd/zqk/system/validate_scenario.go",
	"cmd/zqk/system/validation_cache_sync.go",
	"cmd/zqk/system/validation_scanner_scheduler.go",
	"cmd/zqk/system/wave10_helpers.go",
}

func cmdSystemWave10FinalRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdSystemWave10FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 75 Wave 10 FINAL target files, wave10_helpers.go, and this regression test.
func TestCmdSystemWave10FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	if len(cmdSystemWave10FinalRemediatedRelPaths) != cmdSystemWave10FinalExpectedCount {
		t.Fatalf("expected %d Wave 10 rel paths, got %d", cmdSystemWave10FinalExpectedCount, len(cmdSystemWave10FinalRemediatedRelPaths))
	}

	repoRoot := cmdSystemWave10FinalRepoRoot(t)
	targets := append([]string(nil), cmdSystemWave10FinalRemediatedRelPaths...)
	targets = append(targets, cmdSystemWave10FinalRegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdSystemWave10FinalZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor.AuditFile
// on every remediated Wave 10 FINAL file in cmd/zqk/system and asserts zero blocking findings.
func TestCmdSystemWave10FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdSystemWave10FinalRepoRoot(t)
	auditor := NewASTAuditor()
	for _, rel := range cmdSystemWave10FinalRemediatedRelPaths {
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

// TestCmdSystemWave10FinalZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures covering swallowed errors, oversized functions, direct storage
// instantiation, concrete storage parameter coupling, long conditional chains, and verbose map assertions.
func TestCmdSystemWave10FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_system_wave10_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package systemneg\n\nfunc syncOut() error { return nil }\n\nfunc dropErr() {\n\t_ = syncOut()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_system_wave10_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdSystemWave10FinalOversizedLineCap),
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "cmd_system_wave10_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package systemneg\n\nimport \"context\"\n\nfunc openFactory(ctx context.Context, root string, storage any) any {\n\treturn storage.NewStorageFactory(ctx, root)\n}\n",
		},
		{
			name:     "concrete storage parameter coupling",
			fileName: "cmd_system_wave10_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package systemneg\n\nfunc inspectStore(cas *storage.ContentAddressableStorage) int {\n\tif cas == nil {\n\t\treturn 0\n\t}\n\treturn 1\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_system_wave10_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package systemneg\n\nfunc pickBranch(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "cmd_system_wave10_neg_verbose_map_assert.go",
			wantType: "abstraction_violation",
			src:      "package systemneg\n\nfunc extractTitle(m map[string]any) string {\n\tif v, ok := m[\"title\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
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
