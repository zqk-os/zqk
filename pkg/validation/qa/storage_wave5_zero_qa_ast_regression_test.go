// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const storageWave5RegressionTestRel = "pkg/validation/qa/storage_wave5_zero_qa_ast_regression_test.go"

func storageWave5TargetFiles() []string {
	return []string{
		"pkg/storage/audit_aggregation_aggregate.go",
		"pkg/storage/audit_aggregation_query.go",
		"pkg/storage/audit_event_buffer_initialization.go",
		"pkg/storage/bulk_delete_optimized_exec.go",
		"pkg/storage/change_journal_aggregation_query.go",
		"pkg/storage/change_journal_fallback_cache.go",
		"pkg/storage/file_lock_metrics_async.go",
		"pkg/storage/file_transaction_commit.go",
		"pkg/storage/hash_registry_manager.go",
		"pkg/storage/high_volume_event_cache_build.go",
		"pkg/storage/ipc_server.go",
		"pkg/storage/metrics_framework.go",
		"pkg/storage/object_draft_plane.go",
		"pkg/storage/object_draft_plane_match.go",
		"pkg/storage/object_draft_plane_sweep.go",
		"pkg/storage/object_storage_file_cas_impl.go",
		"pkg/storage/object_storage_file_create_helpers_impl.go",
		"pkg/storage/object_storage_file_delete_body.go",
		"pkg/storage/object_storage_file_delete_helpers_impl.go",
		"pkg/storage/object_storage_file_init_impl.go",
		"pkg/storage/object_storage_file_list_cas_impl.go",
		"pkg/storage/object_storage_file_list_filtering_impl.go",
		"pkg/storage/object_storage_file_list_query_helpers_impl.go",
		"pkg/storage/object_storage_file_path.go",
		"pkg/storage/object_storage_file_validation_impl.go",
		"pkg/storage/object_storage_graph_crud.go",
		"pkg/storage/object_storage_graph_delete.go",
		"pkg/storage/object_storage_graph_snapshot.go",
		"pkg/storage/operation_executor_cache.go",
		"pkg/storage/operation_executor_types.go",
		"pkg/storage/operation_helper.go",
		"pkg/storage/reverse_reference_index_live_objects.go",
		"pkg/storage/runtime_delta_config.go",
		"pkg/storage/semantic_compression_config.go",
		"pkg/storage/snapshot_manager.go",
		"pkg/storage/snapshot_operation_queue.go",
		"pkg/storage/storage_common.go",
		"pkg/storage/storage_factory.go",
		"pkg/storage/stream_delta_config.go",
		"pkg/storage/unified_metrics_collector.go",
	}
}

// TestStorageWave5ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 40 refactored Wave 5 pkg/storage files and this regression guard.
func TestStorageWave5ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	targets := storageWave5TargetFiles()
	if len(targets) != 40 {
		t.Fatalf("expected 40 Wave 5 target files, got %d", len(targets))
	}
	auditTargets := append(targets, storageWave5RegressionTestRel)

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestStorageWave5ZeroQAAST_OperationalDynamicProof exercises live refactored Wave 5
// pkg/storage surfaces and audits them via ASTAuditor.AuditFile.
func TestStorageWave5ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	expanded := storage.ExpandIDRange("AUD-1..AUD-3")
	if !slices.Equal(expanded, []string{"AUD-1", "AUD-2", "AUD-3"}) {
		t.Fatalf("ExpandIDRange(AUD-1..AUD-3) = %v, want [AUD-1 AUD-2 AUD-3]", expanded)
	}

	policy := storage.GetDefaultCompressionPolicyForKind(objects.KindAuditEvent)
	if policy == nil || policy.Algorithm != "zlib" {
		t.Fatalf("unexpected compression policy for audit_event: %+v", policy)
	}

	if err := storage.RequireDraftPlaneApplyGate(storage.ObjectDraftPlaneMatchOptions{}, "sweep"); err == nil {
		t.Fatal("expected RequireDraftPlaneApplyGate to fail closed without All or Max+filters")
	}

	obj := map[string]any{
		objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyID:   "BLI-WAVE5-1",
	}
	storage.EnsureObjectMetadata(context.Background(), obj, pkgctx.NewSystemSecurityContext(), true, nil)
	if objects.GetString(obj, objects.FieldKeyStatus) == "" {
		t.Fatal("expected EnsureObjectMetadata to populate lifecycle status on create")
	}

	collector := storage.NewUnifiedMetricsCollector(storage.UnifiedMetricsCollectorConfig{})
	if collector == nil || collector.GetCollector("cas") == nil {
		t.Fatal("expected NewUnifiedMetricsCollector to wire CAS collector via DI")
	}

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, storageWave5TargetFiles())
}

// TestStorageWave5ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor remains fail-closed
// on synthetic swallowed-error, DI instantiation, concrete StorageContext, and god-function fixtures.
func TestStorageWave5ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "storage_wave5_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc flush() error { return nil }\n\nfunc run() {\n\t_ = flush()\n}\n",
		},
		{
			name:     "direct CAS storage instantiation",
			fileName: "storage_wave5_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage/filecas\"\n\nfunc openCAS(dir, kind string) any {\n\treturn filecas.NewContentAddressableStorage(dir, kind)\n}\n",
		},
		{
			name:     "concrete StorageContext parameter",
			fileName: "storage_wave5_neg_concrete_ctx.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc query(storageCtx *pkgctx.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "storage_wave5_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
