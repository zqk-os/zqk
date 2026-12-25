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

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	storageCASQAMinProdFiles     = 24
	storageCASQAPkgRel           = "pkg/storage/cas"
	storageCASQARegressionRel    = "pkg/validation/qa/storage_cas_zero_qa_ast_regression_test.go"
	storageCASQAOversizedLineCap = 108
)

var storageCASQARemediatedRelPaths = []string{
	"pkg/storage/cas/cas_corruption_repair.go",
	"pkg/storage/cas/cas_duplicate_id_inventory.go",
	"pkg/storage/cas/cas_facade.go",
	"pkg/storage/cas/cas_index_write_queue_management.go",
	"pkg/storage/cas/cas_index_write_queue_types.go",
	"pkg/storage/cas/cas_index_write_queue_worker.go",
	"pkg/storage/cas/cas_live_path_resolve.go",
	"pkg/storage/cas/cas_metrics_collector.go",
	"pkg/storage/cas/cas_orphan_cleanup_queue_worker.go",
	"pkg/storage/cas/cas_orphan_guard.go",
	"pkg/storage/cas/cas_pending_visibility_cache.go",
	"pkg/storage/cas/cas_recovery.go",
}

func storageCASQARepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

func storageCASQABuildOversizedFuncSrc(lineCount int) string {
	var b strings.Builder
	b.WriteString("package storagecasneg\n\nfunc storageCASOversized(x int) int {\n")
	for i := 0; i < lineCount; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestStorageCASZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test .go file under pkg/storage/cas and this regression test.
func TestStorageCASZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := storageCASQARepoRoot(t)
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, storageCASQAPkgRel)
	if len(prodFiles) < storageCASQAMinProdFiles {
		t.Fatalf("expected at least %d non-test .go files in %s, got %d", storageCASQAMinProdFiles, storageCASQAPkgRel, len(prodFiles))
	}

	targets := append([]string(nil), prodFiles...)
	targets = append(targets, storageCASQARegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestStorageCASZeroQAAST_OperationalDynamicProof dynamically audits all remediated
// production files in pkg/storage/cas via ASTAuditor.AuditFile, confirming zero blocking findings.
func TestStorageCASZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := storageCASQARepoRoot(t)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, storageCASQARemediatedRelPaths)
}

// TestStorageCASZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go fixtures containing swallowed errors, oversized functions, concrete storage
// parameters, and direct storage instantiation so the pkg/storage/cas guard cannot pass vacuously.
func TestStorageCASZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "storage_cas_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package storagecasneg\n\nfunc evictPending() error { return nil }\n\nfunc dropErr() {\n\t_ = evictPending()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "storage_cas_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      storageCASQABuildOversizedFuncSrc(storageCASQAOversizedLineCap),
		},
		{
			name:     "concrete storage parameter",
			fileName: "storage_cas_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package storagecasneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage/filecas\"\n\nfunc inspectCAS(cas *filecas.ContentAddressableStorage) bool {\n\treturn cas != nil\n}\n",
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "storage_cas_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package storagecasneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage/filecas\"\n\nfunc openCAS(dir, kind string) any {\n\treturn filecas.NewContentAddressableStorage(dir, kind)\n}\n",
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
