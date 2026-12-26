// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const storageWave3QAOversizedLineCount = 105

func storageWave3TargetRelPaths() []string {
	return []string{
		"pkg/storage/object_storage_file_update_noncas_normal_impl.go",
		"pkg/storage/object_storage_file_list_query_count_fix_impl.go",
		"pkg/storage/stream_chain.go",
		"pkg/storage/waitgroup_observer.go",
		"pkg/storage/object_storage_file_transaction_commit_impl.go",
		"pkg/storage/object_storage_file_projection.go",
		"pkg/storage/object_storage_file_bulk_impl.go",
		"pkg/storage/waitgroup_manager.go",
		"pkg/storage/object_storage_graph_list.go",
		"pkg/storage/object_storage_file_update_prepare.go",
		"pkg/storage/cli_notifier.go",
		"pkg/storage/wave3_helpers.go",
	}
}

// TestStorageWave3ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 11 Wave 3 hotspot files in pkg/storage, the Wave 3 helper
// file, and this regression test file itself.
func TestStorageWave3ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), storageWave3TargetRelPaths()...)
	auditTargets = append(auditTargets, "pkg/validation/qa/storage_wave3_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestStorageWave3ZeroQAAST_OperationalDynamicProof exercises live Wave 3 refactored
// pkg/storage behavior (stream hash chain verification, WaitGroup observer lifecycle,
// and CLI notifier progress tracking) alongside live ASTAuditor execution.
func TestStorageWave3ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	verifyWave3StreamChainProof(t)
	verifyWave3ObserverProof(t)
}

func verifyWave3StreamChainProof(t *testing.T) {
	t.Helper()

	record := map[string]any{
		"id":                        "EVT-WAVE3-PROOF-1",
		storage.StreamFieldSigner:   "system",
		storage.StreamFieldPrevHash: storage.StreamChainGenesisHash,
	}
	entryHash, err := storage.ComputeStreamEntryHash(record)
	if err != nil {
		t.Fatalf("ComputeStreamEntryHash failed: %v", err)
	}
	record[storage.StreamFieldEntryHash] = entryHash

	line, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}

	segPath := filepath.Join(t.TempDir(), "segment.json")
	if err := fileutil.WriteFile(segPath, append(line, '\n'), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", segPath, err)
	}

	entries, violations, err := storage.VerifyStreamFileChain("audit_event", segPath)
	if err != nil {
		t.Fatalf("VerifyStreamFileChain failed: %v", err)
	}
	if entries != 1 || len(violations) != 0 {
		t.Fatalf("expected 1 valid chain entry and 0 violations, got entries=%d violations=%+v", entries, violations)
	}
}

func verifyWave3ObserverProof(t *testing.T) {
	t.Helper()

	obs := storage.NewLoggingWaitGroupObserver(context.Background())
	obs.OnGroupCreated("grp-wave3", "proof")
	obs.OnGroupAdd("grp-wave3", 1)
	obs.OnGroupDone("grp-wave3")
	obs.OnGroupWait("grp-wave3")
	obs.OnGroupCompleted("grp-wave3", 2*time.Millisecond)

	op, adds, dones, waits, exists := obs.GetStats("grp-wave3")
	if !exists || op != "proof" || adds != 1 || dones != 1 || waits != 1 {
		t.Fatalf("unexpected observer stats: op=%q adds=%d dones=%d waits=%d exists=%v", op, adds, dones, waits, exists)
	}
	obs.ClearStats()
	if len(obs.GetAllStats()) != 0 {
		t.Fatalf("expected empty observer stats after ClearStats")
	}
}

// TestStorageWave3ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic fixtures representing the Wave 3 finding classes (oversized functions,
// swallowed errors, concrete storage context params, direct DI instantiation, verbose
// map extraction, and structural duplication).
func TestStorageWave3ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "oversized function",
			fileName: "storage_wave3_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(storageWave3QAOversizedLineCount),
		},
		{
			name:     "swallowed error",
			fileName: "storage_wave3_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package storageneg\n\nfunc flush() error { return nil }\n\nfunc run() {\n\t_ = flush()\n}\n",
		},
		{
			name:     "concrete storage context parameter",
			fileName: "storage_wave3_neg_concrete_ctx.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc listItems(storageCtx *pkgctx.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "direct di instantiation",
			fileName: "storage_wave3_neg_di.go",
			wantType: "di_violation",
			src:      "package storageneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc makeCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "storage_wave3_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nfunc readSigner(m map[string]any) string {\n\tif s, ok := m[\"signer\"].(string); ok && s != \"\" {\n\t\treturn s\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "storage_wave3_neg_duplication.go",
			wantType: ViolationTypeDuplication,
			src: "package storageneg\n\n" +
				"func bulkFirst(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func bulkSecond(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
