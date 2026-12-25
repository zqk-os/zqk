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
	storageWave6FinalExpectedCount    = 65
	storageWave6FinalRegressionRel    = "pkg/validation/qa/storage_wave6_final_zero_qa_ast_regression_test.go"
	storageWave6FinalOversizedLineCap = 108
)

var storageWave6FinalRemediatedRelPaths = []string{
	"pkg/storage/audit_aggregation_config.go",
	"pkg/storage/audit_aggregation_metric.go",
	"pkg/storage/audit_aggregation.go",
	"pkg/storage/audit_event_buffer_flush.go",
	"pkg/storage/audit_event_buffer_registry.go",
	"pkg/storage/audit_events_helper_create.go",
	"pkg/storage/audit_events_helper.go",
	"pkg/storage/audit_events.go",
	"pkg/storage/audit_metrics_collect.go",
	"pkg/storage/audit_object_query.go",
	"pkg/storage/audit_stream_migrate.go",
	"pkg/storage/batch_processor.go",
	"pkg/storage/batching_storage_provider.go",
	"pkg/storage/bucketing_config.go",
	"pkg/storage/bucketing_strategy_loader.go",
	"pkg/storage/bulk_delete_optimized.go",
	"pkg/storage/cas_facade_exports.go",
	"pkg/storage/cas_index_subscriber.go",
	"pkg/storage/cascade_delete_bfs.go",
	"pkg/storage/change_journal_aggregation_metric.go",
	"pkg/storage/change_journal_aggregation.go",
	"pkg/storage/change_journal_compaction_service.go",
	"pkg/storage/change_journal_helper.go",
	"pkg/storage/change_journal_reconstruction.go",
	"pkg/storage/darwin_cas_visibility_wait.go",
	"pkg/storage/dependents_lookup.go",
	"pkg/storage/documentation_policy_validator.go",
	"pkg/storage/export_import.go",
	"pkg/storage/file_lock_metrics_collector.go",
	"pkg/storage/graph_spec_derived_indexes.go",
	"pkg/storage/hash_mismatch_fix_strategy.go",
	"pkg/storage/hash_registry_persist.go",
	"pkg/storage/lifecycle_complete_defaults.go",
	"pkg/storage/mkdir_layout_test_helpers_internal.go",
	"pkg/storage/object_storage_comprehensive_test_helper_ids.go",
	"pkg/storage/object_storage_comprehensive_test_helper_status.go",
	"pkg/storage/object_storage_file_aggregate_impl.go",
	"pkg/storage/object_storage_file_create_impl.go",
	"pkg/storage/object_storage_file_helpers_read_impl.go",
	"pkg/storage/object_storage_file_list_collection.go",
	"pkg/storage/object_storage_file_move_impl.go",
	"pkg/storage/object_storage_file_rename_impl.go",
	"pkg/storage/object_storage_file_search_impl.go",
	"pkg/storage/object_storage_file_test_bootstrap.go",
	"pkg/storage/object_storage_file_update_kernel.go",
	"pkg/storage/object_storage_file_update_lock.go",
	"pkg/storage/object_storage_file_update_thin_impl.go",
	"pkg/storage/object_storage_file_validation_helpers_impl.go",
	"pkg/storage/object_storage_file.go",
	"pkg/storage/object_storage_graph_aggregate.go",
	"pkg/storage/object_storage_graph_bulk_delete.go",
	"pkg/storage/object_storage_graph_search.go",
	"pkg/storage/object_storage_graph_traversal.go",
	"pkg/storage/object_storage_graph_validation.go",
	"pkg/storage/operation_executor_shutdown.go",
	"pkg/storage/operation_executor_workers.go",
	"pkg/storage/purego_indexer.go",
	"pkg/storage/rpn_evaluator.go",
	"pkg/storage/stream_config.go",
	"pkg/storage/stream_path_resolver.go",
	"pkg/storage/stream_stewardship.go",
	"pkg/storage/stream_storage.go",
	"pkg/storage/tsdb_provider_embedded.go",
	"pkg/storage/verification_outcome_authority.go",
	"pkg/storage/work_envelope_backfill.go",
}

func storageWave6FinalRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestStorageWave6FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 65 Wave 6 production files in pkg/storage and this regression test itself.
func TestStorageWave6FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	if len(storageWave6FinalRemediatedRelPaths) != storageWave6FinalExpectedCount {
		t.Fatalf("expected %d Wave 6 rel paths, got %d", storageWave6FinalExpectedCount, len(storageWave6FinalRemediatedRelPaths))
	}

	repoRoot := storageWave6FinalRepoRoot(t)
	targets := append([]string(nil), storageWave6FinalRemediatedRelPaths...)
	targets = append(targets, storageWave6FinalRegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestStorageWave6FinalZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor.AuditFile
// on every remediated Wave 6 file in pkg/storage and asserts zero blocking findings.
func TestStorageWave6FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := storageWave6FinalRepoRoot(t)
	auditor := NewASTAuditor()
	for _, rel := range storageWave6FinalRemediatedRelPaths {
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

// TestStorageWave6FinalZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures covering swallowed errors, oversized functions, concrete storage
// parameters, direct storage instantiation, long conditional chains, and duplication.
func TestStorageWave6FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "storage_wave6_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package wave6neg\n\nfunc flushIndex() error { return nil }\n\nfunc dropErr() {\n\t_ = flushIndex()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "storage_wave6_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(storageWave6FinalOversizedLineCap),
		},
		{
			name:     "concrete storage parameter",
			fileName: "storage_wave6_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package wave6neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc queryWithConcrete(storageCtx *pkgctx.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "storage_wave6_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package wave6neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc openStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "storage_wave6_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package wave6neg\n\nfunc routeStep(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "storage_wave6_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package wave6neg\n\nfunc calcAlpha(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc calcBeta(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "storage_wave6_neg_verbose_map_assert.go",
			wantType: "abstraction_violation",
			src:      "package wave6neg\n\nfunc readKey(m map[string]any) string {\n\tif v, ok := m[\"k\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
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
