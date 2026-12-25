// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	storageIDGenQAMinProdFiles      = 14
	storageIDGenQARegressionTestRel = "pkg/validation/qa/storage_id_generation_zero_qa_ast_regression_test.go"
)

func storageIDGenQARepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return root
}

func storageIDGenQABuildOversizedFuncFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package idgenneg\n\nfunc oversizedIDGenHandler(x int) int {\n")
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestStorageIDGenerationZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test Go source file under pkg/storage/id_generation and this
// regression test file itself.
func TestStorageIDGenerationZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := storageIDGenQARepoRoot(t)
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, "pkg/storage/id_generation")
	if len(prodFiles) < storageIDGenQAMinProdFiles {
		t.Fatalf("expected at least %d non-test .go files under pkg/storage/id_generation, got %d", storageIDGenQAMinProdFiles, len(prodFiles))
	}

	targets := append([]string(nil), prodFiles...)
	targets = append(targets, storageIDGenQARegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestStorageIDGenerationZeroQAAST_OperationalDynamicProof executes live ASTAuditor.AuditFile
// across all remediated production files in pkg/storage/id_generation, confirming zero
// blocking findings.
func TestStorageIDGenerationZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := storageIDGenQARepoRoot(t)
	remediatedFiles := []string{
		"pkg/storage/id_generation/batch_generator.go",
		"pkg/storage/id_generation/batch_generator_scan.go",
		"pkg/storage/id_generation/dir_scan_cache_lookup.go",
		"pkg/storage/id_generation/init.go",
		"pkg/storage/id_generation/lock_helpers.go",
		"pkg/storage/id_generation/pool.go",
		"pkg/storage/id_generation/queue.go",
		"pkg/storage/id_generation/refill_batch.go",
		"pkg/storage/id_generation/registry.go",
		"pkg/storage/id_generation/sequence_file.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestStorageIDGenerationZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, oversized (>100-line) functions, and
// identical-body duplication so the pkg/storage/id_generation zero-debt guard cannot pass vacuously.
func TestStorageIDGenerationZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "idgen_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package idgenneg\n\nfunc allocateID() error { return nil }\n\nfunc ignoreAlloc() {\n\t_ = allocateID()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "idgen_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      storageIDGenQABuildOversizedFuncFixture(110),
		},
		{
			name:     "identical body duplication",
			fileName: "idgen_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package idgenneg\n\nfunc seqAlpha(seq int) int {\n\ta := seq + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc seqBeta(seq int) int {\n\ta := seq + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
