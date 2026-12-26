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

var storageSubpkgsQATargetPackages = []string{
	"pkg/storage/file",
	"pkg/storage/wal",
	"pkg/storage/crud",
	"pkg/storage/migration",
	"pkg/storage/graph",
	"pkg/storage/audit",
}

const (
	storageSubpkgsQAMinProductionFiles = 85
	storageSubpkgsQARegressionTestRel  = "pkg/validation/qa/storage_subpkgs_zero_qa_ast_regression_test.go"
)

func storageSubpkgsQARepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return root
}

func storageSubpkgsQABuildOversizedFunctionFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package storageneg\n\nfunc oversizedStorageHelper(x int) int {\n")
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestStorageSubpkgsZeroQAAST_StaticFloorInvariant recursively audits every production .go
// file across pkg/storage/{file,wal,crud,migration,graph,audit} and this regression test itself,
// asserting minimum file-count floors and zero blocking ASTAuditor findings.
func TestStorageSubpkgsZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := storageSubpkgsQARepoRoot(t)
	var targets []string
	for _, pkgRel := range storageSubpkgsQATargetPackages {
		pkgFiles := collectProductionGoFilesRecursive(t, repoRoot, pkgRel)
		if len(pkgFiles) < 1 {
			t.Fatalf("expected at least 1 production .go file in %s, got 0", pkgRel)
		}
		targets = append(targets, pkgFiles...)
	}
	if len(targets) < storageSubpkgsQAMinProductionFiles {
		t.Fatalf("expected at least %d production .go files across 6 storage subpackages, got %d", storageSubpkgsQAMinProductionFiles, len(targets))
	}

	targets = append(targets, storageSubpkgsQARegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestStorageSubpkgsZeroQAAST_OperationalDynamicProof executes live ASTAuditor.AuditFile across
// all 14 remediated production files in pkg/storage/{file,wal,crud,migration,graph,audit}.
func TestStorageSubpkgsZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := storageSubpkgsQARepoRoot(t)
	remediatedFiles := []string{
		"pkg/storage/audit/merge.go",
		"pkg/storage/crud/file_aggregate.go",
		"pkg/storage/crud/file_cas.go",
		"pkg/storage/crud/file_list_main.go",
		"pkg/storage/crud/file_search.go",
		"pkg/storage/file/file_lock.go",
		"pkg/storage/file/file_lock_strategy.go",
		"pkg/storage/file/file_lock_strategy_metrics.go",
		"pkg/storage/file/sharded_lock_strategy.go",
		"pkg/storage/graph/graph_lock.go",
		"pkg/storage/migration/dsia_migration_utility.go",
		"pkg/storage/migration/hash_migration.go",
		"pkg/storage/wal/object_wal_impl.go",
		"pkg/storage/wal/wal_processing_wait_checkpoint.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestStorageSubpkgsZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go fixtures containing swallowed errors, oversized functions, concrete StorageContext
// coupling, and direct CAS instantiation so the zero-debt guard cannot pass vacuously.
func TestStorageSubpkgsZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "storage_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package storageneg\n\nfunc closeLock() error { return nil }\n\nfunc ignoreClose() {\n\t_ = closeLock()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "storage_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      storageSubpkgsQABuildOversizedFunctionFixture(110),
		},
		{
			name:     "concrete storage context parameter",
			fileName: "storage_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package storageneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badLimit(storageCtx *pkgctx.StorageContext) int {\n\treturn storageCtx.MaxPageSize\n}\n",
		},
		{
			name:     "direct cas instantiation",
			fileName: "storage_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package storageneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage/filecas\"\n\nfunc openCAS(dir, kind string) any {\n\treturn filecas.NewContentAddressableStorage(dir, kind)\n}\n",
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
