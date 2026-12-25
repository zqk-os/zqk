// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"
)

const storageWave2QAOversizedLineCount = 105

func storageWave2QATargetFiles() []string {
	return []string{
		filepath.Join("pkg", "storage", "snapshot_proxy.go"),
		filepath.Join("pkg", "storage", "deferred_hash_update.go"),
		filepath.Join("pkg", "storage", "operation_queue.go"),
		filepath.Join("pkg", "storage", "stream_registry_compact.go"),
		filepath.Join("pkg", "storage", "storage_orchestrator.go"),
		filepath.Join("pkg", "storage", "queue_shutdown_coordinator.go"),
		filepath.Join("pkg", "storage", "object_write_buffer.go"),
		filepath.Join("pkg", "storage", "file_transaction_coordinator.go"),
		filepath.Join("pkg", "storage", "wave2_lock_helpers.go"),
	}
}

// TestStorageWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 8 Wave-2 remediated Tier-0 pkg/storage hotspots, the shared
// lock helper file, and this regression guard itself.
func TestStorageWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), storageWave2QATargetFiles()...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "storage_wave2_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestStorageWave2ZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// across all 8 Wave-2 remediated Tier-0 pkg/storage production files and extracted helper.
func TestStorageWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := storageWave2QATargetFiles()
	if len(targets) != 9 {
		t.Fatalf("expected 9 Wave-2 target/helper files in pkg/storage, got %d", len(targets))
	}

	auditor := NewASTAuditor()
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
	}
}

func storageWave2QAAssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
	t.Helper()

	violations, err := auditor.AuditSource(fileName, src)
	if err != nil {
		t.Fatalf("AuditSource(%s) failed: %v", fileName, err)
	}
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking %s finding for %s, got %+v", wantType, fileName, violations)
}

// TestStorageWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on swallowed errors, concrete storage parameters, oversized functions, and duplicated closures.
func TestStorageWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc runLock() error { return nil }\n\nfunc discard() {\n\t_ = runLock()\n}\n"
		storageWave2QAAssertSyntheticFinding(t, auditor, "storage_wave2_neg_swallow.go", "error_handling_debt", src)
	})
	t.Run("concrete storage parameter", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc listObjects(storageCtx *pkgctx.StorageContext) bool {\n\treturn storageCtx != nil\n}\n"
		storageWave2QAAssertSyntheticFinding(t, auditor, "storage_wave2_neg_param.go", "abstraction_violation", src)
	})
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		storageWave2QAAssertSyntheticFinding(t, auditor, "storage_wave2_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(storageWave2QAOversizedLineCount))
	})
	t.Run("duplicated closure", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc first(items []string) []string {\n\tout := make([]string, len(items))\n\tcopy(out, items)\n\treturn out\n}\n\nfunc second(items []string) []string {\n\tout := make([]string, len(items))\n\tcopy(out, items)\n\treturn out\n}\n"
		storageWave2QAAssertSyntheticFinding(t, auditor, "storage_wave2_neg_dup.go", "duplication_anti_pattern", src)
	})
}
