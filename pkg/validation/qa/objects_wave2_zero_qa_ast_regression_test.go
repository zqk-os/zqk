// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const objectsWave2QAExpectedMinFileCount = 90

func objectsWave2QATargetFiles() []string {
	return []string{
		filepath.Join("pkg", "objects", "spec_index.go"),
		filepath.Join("pkg", "objects", "spec_loader.go"),
		filepath.Join("pkg", "objects", "spec_loader_cache.go"),
		filepath.Join("pkg", "objects", "spec_loader_metrics.go"),
		filepath.Join("pkg", "objects", "spec_roots.go"),
		filepath.Join("pkg", "objects", "spec_to_metaschema.go"),
		filepath.Join("pkg", "objects", "spec_validator.go"),
		filepath.Join("pkg", "objects", "status_checker.go"),
		filepath.Join("pkg", "objects", "status_normalize.go"),
		filepath.Join("pkg", "objects", "trait_registry.go"),
		filepath.Join("pkg", "objects", "value_validation.go"),
	}
}

func objectsWave2QACollectProductionFiles(t *testing.T, repoRoot string) []string {
	t.Helper()

	objectsDir := filepath.Join(repoRoot, "pkg", "objects")
	var relPaths []string
	if err := filepath.WalkDir(objectsDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d == nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	}); err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", objectsDir, err)
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestObjectsWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across 100% of non-test Go files in Tier-0 pkg/objects (all 90+ files)
// and this regression guard itself.
func TestObjectsWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := objectsWave2QACollectProductionFiles(t, repoRoot)
	if len(auditTargets) < objectsWave2QAExpectedMinFileCount {
		t.Fatalf("expected at least %d non-test .go files in pkg/objects, got %d", objectsWave2QAExpectedMinFileCount, len(auditTargets))
	}
	auditTargets = append(auditTargets, "pkg/validation/qa/objects_wave2_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestObjectsWave2ZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// across all 11 Wave-2 remediated Tier-0 pkg/objects production files.
func TestObjectsWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := objectsWave2QATargetFiles()
	if len(targets) != 11 {
		t.Fatalf("expected 11 Wave-2 target files in pkg/objects, got %d", len(targets))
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

func objectsWave2QAAssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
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

// TestObjectsWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on oversized functions, swallowed errors, long conditional chains, and duplicated helpers.
func TestObjectsWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		objectsWave2QAAssertSyntheticFinding(t, auditor, "objects_wave2_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(105))
	})
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		objectsWave2QAAssertSyntheticFinding(t, auditor, "objects_wave2_neg_swallow.go", "error_handling_debt", "package neg\n\nfunc loadSpec() error { return nil }\n\nfunc run() {\n\t_ = loadSpec()\n}\n")
	})
	t.Run("long conditional chain", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc pick(k string) int {\n\tif k == \"a\" {\n\t\treturn 1\n\t} else if k == \"b\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n"
		objectsWave2QAAssertSyntheticFinding(t, auditor, "objects_wave2_neg_chain.go", "abstraction_violation", src)
	})
	t.Run("duplicated helper", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc readA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc readB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n"
		objectsWave2QAAssertSyntheticFinding(t, auditor, "objects_wave2_neg_dup.go", "duplication_anti_pattern", src)
	})
}
