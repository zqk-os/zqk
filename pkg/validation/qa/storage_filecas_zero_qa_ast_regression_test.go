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
	storageFileCASQAMinProdFiles      = 22
	storageFileCASQAPkgRel            = "pkg/storage/filecas"
	storageFileCASQARegressionTestRel = "pkg/validation/qa/storage_filecas_zero_qa_ast_regression_test.go"
	storageFileCASQAOversizedLineCap  = 108
)

var storageFileCASQARemediatedRelPaths = []string{
	"pkg/storage/filecas/blob_cache.go",
	"pkg/storage/filecas/cas_index_temp_cleanup.go",
	"pkg/storage/filecas/content_addressable_storage_crud.go",
	"pkg/storage/filecas/content_addressable_storage_file.go",
	"pkg/storage/filecas/content_addressable_storage_index.go",
	"pkg/storage/filecas/content_addressable_storage_types.go",
	"pkg/storage/filecas/content_addressable_storage_update.go",
	"pkg/storage/filecas/stream_segment_chunker.go",
}

func storageFileCASQARepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestStorageFileCASZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all production Go files in pkg/storage/filecas and this regression test itself.
func TestStorageFileCASZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := storageFileCASQARepoRoot(t)
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, storageFileCASQAPkgRel)
	if len(prodFiles) < storageFileCASQAMinProdFiles {
		t.Fatalf("expected at least %d non-test .go files in %s, got %d", storageFileCASQAMinProdFiles, storageFileCASQAPkgRel, len(prodFiles))
	}

	targets := append([]string(nil), prodFiles...)
	targets = append(targets, storageFileCASQARegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestStorageFileCASZeroQAAST_OperationalDynamicProof dynamically audits all 8
// remediated production files in pkg/storage/filecas via ASTAuditor.AuditFile.
func TestStorageFileCASZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := storageFileCASQARepoRoot(t)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, storageFileCASQARemediatedRelPaths)
}

// TestStorageFileCASZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, oversized functions, long conditional
// chains, and duplicated bodies so the pkg/storage/filecas zero-debt guard cannot pass vacuously.
func TestStorageFileCASZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "storage_filecas_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package filecasneg\n\nfunc flushIndex() error { return nil }\n\nfunc ignoreFlush() {\n\t_ = flushIndex()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "storage_filecas_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(storageFileCASQAOversizedLineCap),
		},
		{
			name:     "long conditional chain",
			fileName: "storage_filecas_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package filecasneg\n\nfunc pickPath(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "storage_filecas_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package filecasneg\n\nfunc computeAlpha(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc computeBeta(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
