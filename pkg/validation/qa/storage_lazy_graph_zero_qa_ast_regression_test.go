// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const storageLazyGraphRegressionTestRel = "pkg/validation/qa/storage_lazy_graph_zero_qa_ast_regression_test.go"

func storageLazyGraphQARepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return root
}

// TestStorageLazyGraphZeroQAAST_StaticFloorInvariant verifies that
// pkg/storage/lazy_graph_storage.go and this regression test have zero blocking
// ASTAuditor findings.
func TestStorageLazyGraphZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := storageLazyGraphQARepoRoot(t)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, []string{
		"pkg/storage/lazy_graph_storage.go",
		storageLazyGraphRegressionTestRel,
	})
}

// TestStorageLazyGraphZeroQAAST_OperationalDynamicProof exercises live
// storage.LazyGraphStorage across lazy initialization, CRUD/query delegation,
// and fail-closed unavailable backend error propagation.
func TestStorageLazyGraphZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("system", []string{"admin"}, []string{"bypass_policy"})
	storageCtx := pkgctx.GetStorageContext()

	newLazy := storage.NewLazyGraphStorage

	// 1. Mock graph backend: lazy init on GetPool + CRUD + List/Count/Exists/Shutdown.
	lazy := newLazy(nil, t.TempDir(), true)
	if pool := lazy.GetPool(); pool == nil {
		t.Fatal("expected non-nil ConnectionPool from mock LazyGraphStorage.GetPool")
	}

	objID := "BLI-lazy-qa-" + strings.ReplaceAll(t.Name(), "/", "_")
	obj := map[string]any{
		objects.FieldKeyID:            objID,
		objects.FieldKeyKind:          "backlog_item",
		objects.FieldKeyTitle:         "Lazy Graph Proof",
		objects.FieldKeyStatus:        "roadmap",
		objects.FieldKeySchemaVersion: "1.0.0",
		objects.FieldKeyCategory:      "development",
	}
	if err := lazy.Create(ctx, secCtx, obj); err != nil {
		t.Fatalf("LazyGraphStorage.Create failed: %v", err)
	}
	got, err := lazy.Read(ctx, secCtx, objID)
	if err != nil {
		t.Fatalf("LazyGraphStorage.Read failed: %v", err)
	}
	if got[objects.FieldKeyID] != objID {
		t.Fatalf("Read ID = %v, want %q", got[objects.FieldKeyID], objID)
	}
	if err := lazy.Update(ctx, secCtx, objID, map[string]any{objects.FieldKeyTitle: "Updated Proof"}); err != nil {
		t.Fatalf("LazyGraphStorage.Update failed: %v", err)
	}
	if _, err := lazy.List(ctx, secCtx, storageCtx, storage.ListFilter{Kind: "backlog_item"}); err != nil {
		t.Fatalf("LazyGraphStorage.List failed: %v", err)
	}
	if err := lazy.Delete(storage.WithTestHardDelete(ctx), secCtx, objID, false); err != nil {
		t.Fatalf("LazyGraphStorage.Delete failed: %v", err)
	}
	if exists, err := lazy.Exists(ctx, secCtx, objID); err != nil || exists {
		t.Fatalf("LazyGraphStorage.Exists after delete = (%v, %v), want (false, nil)", exists, err)
	}
	if err := lazy.Shutdown(ctx); err != nil {
		t.Fatalf("LazyGraphStorage.Shutdown failed: %v", err)
	}

	// 2. Unavailable backend (nil provider, no RPC socket, useMockGraph=false): fail closed.
	unavailable := newLazy(nil, filepath.Join(t.TempDir(), "missing"), false)
	if pool := unavailable.GetPool(); pool != nil {
		t.Fatalf("expected nil pool for unavailable LazyGraphStorage, got %v", pool)
	}
	if err := unavailable.Create(ctx, secCtx, obj); err == nil {
		t.Fatal("expected LazyGraphStorage.Create to fail when no provider or socket exists")
	}
	if _, err := unavailable.Read(ctx, secCtx, objID); err == nil {
		t.Fatal("expected LazyGraphStorage.Read to fail when no provider or socket exists")
	}
}

// TestStorageLazyGraphZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor
// fails closed on synthetic fixtures reproducing the debt classes removed from
// pkg/storage/lazy_graph_storage.go (duplication, abstraction violation, swallowed error).
func TestStorageLazyGraphZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "duplicated lazy-init boilerplate",
			fileName: "lazy_graph_neg_duplication.go",
			wantType: ViolationTypeDuplication,
			src: strings.Join([]string{
				"package lazyneg",
				"",
				"type store struct{ ready bool }",
				"func (s *store) ensure() error { return nil }",
				"func (s *store) Create() error {",
				"\tif err := s.ensure(); err != nil {",
				"\t\treturn err",
				"\t}",
				"\tif !s.ready {",
				"\t\treturn nil",
				"\t}",
				"\treturn nil",
				"}",
				"func (s *store) Update() error {",
				"\tif err := s.ensure(); err != nil {",
				"\t\treturn err",
				"\t}",
				"\tif !s.ready {",
				"\t\treturn nil",
				"\t}",
				"\treturn nil",
				"}",
			}, "\n"),
		},
		{
			name:     "concrete storage context parameter",
			fileName: "lazy_graph_neg_abstraction.go",
			wantType: "abstraction_violation",
			src: strings.Join([]string{
				"package lazyneg",
				"",
				"import pkgctx \"github.com/zqk-os/zqk/pkg/context\"",
				"",
				"func listObjects(storageCtx *pkgctx.StorageContext) error {",
				"\t_ = storageCtx",
				"\treturn nil",
				"}",
			}, "\n"),
		},
		{
			name:     "swallowed initialization error",
			fileName: "lazy_graph_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src: strings.Join([]string{
				"package lazyneg",
				"",
				"func ensureInit() error { return nil }",
				"",
				"func getPool() {",
				"\t_ = ensureInit()",
				"}",
			}, "\n"),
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
