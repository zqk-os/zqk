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
	storageWave4QAExpectedTargetCount = 22
	storageWave4QARegressionTestRel   = "pkg/validation/qa/storage_wave4_zero_qa_ast_regression_test.go"
	storageWave4QAOversizedLineCap    = 105
)

func storageWave4QATargetRelPaths() []string {
	return []string{
		"pkg/storage/bulk_delete_async.go",
		"pkg/storage/change_journal_id_cache.go",
		"pkg/storage/hash_registry.go",
		"pkg/storage/hash_registry_save.go",
		"pkg/storage/io_queue.go",
		"pkg/storage/io_queue_shutdown.go",
		"pkg/storage/object_storage_file_list_cas_general_impl.go",
		"pkg/storage/object_storage_file_list_main_impl.go",
		"pkg/storage/object_storage_file_list_query_impl.go",
		"pkg/storage/object_storage_file_update_merge.go",
		"pkg/storage/object_storage_file_update_persist.go",
		"pkg/storage/object_storage_hybrid.go",
		"pkg/storage/object_storage_hybrid_bulk.go",
		"pkg/storage/object_storage_mesh.go",
		"pkg/storage/object_storage_noop.go",
		"pkg/storage/object_storage_pool_wrapper.go",
		"pkg/storage/privileged_writer_membrane.go",
		"pkg/storage/routing_storage.go",
		"pkg/storage/significant_cache_change.go",
		"pkg/storage/stream_registry_refresh.go",
		"pkg/storage/transactional_storage_wrapper.go",
		"pkg/storage/yaml_parse_cache.go",
	}
}

func storageWave4QARepoAndTargets(t *testing.T) (string, []string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	targets := storageWave4QATargetRelPaths()
	if len(targets) != storageWave4QAExpectedTargetCount {
		t.Fatalf("expected %d Wave-4 target files, got %d", storageWave4QAExpectedTargetCount, len(targets))
	}
	return repoRoot, targets
}

// TestStorageWave4ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 22 Wave-4 remediated Tier-0 pkg/storage files and this regression test itself.
func TestStorageWave4ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot, targets := storageWave4QARepoAndTargets(t)
	auditTargets := append([]string(nil), targets...)
	auditTargets = append(auditTargets, storageWave4QARegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestStorageWave4ZeroQAAST_OperationalDynamicProof verifies live ASTAuditor.AuditFile
// execution across every Wave-4 remediated pkg/storage file without skipping any path.
func TestStorageWave4ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot, targets := storageWave4QARepoAndTargets(t)
	auditor := NewASTAuditor()
	for _, rel := range targets {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if !fileutil.Exists(absPath) {
			t.Fatalf("expected Wave-4 target file %s to exist", absPath)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
	}
}

// TestStorageWave4ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures matching every Wave-4 finding class so the guard cannot pass vacuously.
func TestStorageWave4ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "concrete storage parameter",
			fileName: "storage_wave4_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nfunc list(storageCtx *pkgctx.StorageContext) error {\n\treturn nil\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "storage_wave4_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(storageWave4QAOversizedLineCap),
		},
		{
			name:     "long conditional chain",
			fileName: "storage_wave4_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nfunc branch(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "storage_wave4_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nfunc idOf(m map[string]any) string {\n\tif v, ok := m[\"id\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "swallowed error",
			fileName: "storage_wave4_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package storageneg\n\nfunc flush() error { return nil }\n\nfunc run() {\n\t_ = flush()\n}\n",
		},
		{
			name:     "duplicated helper body",
			fileName: "storage_wave4_neg_dup.go",
			wantType: ViolationTypeDuplication,
			src:      "package storageneg\n\nfunc lockA(v int) int {\n\ta := v + 1\n\tb := a * 2\n\treturn b\n}\n\nfunc lockB(v int) int {\n\ta := v + 1\n\tb := a * 2\n\treturn b\n}\n",
		},
		{
			name:     "generator instantiation anti-pattern",
			fileName: "storage_wave4_neg_generator.go",
			wantType: "performance_anti_pattern",
			src:      "package storageneg\n\nfunc initGen() {\n\tidgen.GetBatchIDGenerator()\n}\n",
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
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
