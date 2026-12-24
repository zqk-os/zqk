// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	objIDCacheQAMinProdFiles     = 11
	objIDCacheQARegressionRel    = "pkg/validation/qa/objectidcache_zero_qa_ast_regression_test.go"
	objIDCacheQAPkgRel           = "pkg/objectidcache"
	objIDCacheQAOversizedLineCap = 108
)

var objIDCacheQARefactoredRelPaths = []string{
	"pkg/objectidcache/accessors.go",
	"pkg/objectidcache/build.go",
	"pkg/objectidcache/cache.go",
	"pkg/objectidcache/cache_queries.go",
	"pkg/objectidcache/cache_warm.go",
}

func objIDCacheQARepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

func objIDCacheQACollectProdFiles(t *testing.T, repoRoot string) []string {
	t.Helper()
	absDir := filepath.Join(repoRoot, filepath.FromSlash(objIDCacheQAPkgRel))
	var files []string
	walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", absDir, walkErr)
	}
	sort.Strings(files)
	return files
}

func objIDCacheQABuildOversizedFuncSrc(lineCount int) string {
	var b strings.Builder
	b.WriteString("package negbig\n\nfunc objIDCacheTooBig(x int) int {\n")
	for i := 0; i < lineCount; i++ {
		fmt.Fprintf(&b, "\tx += %d\n", i+1)
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestObjectIDCacheZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all non-test .go files under pkg/objectidcache and this regression test.
func TestObjectIDCacheZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := objIDCacheQARepoRoot(t)
	prodFiles := objIDCacheQACollectProdFiles(t, repoRoot)
	if len(prodFiles) < objIDCacheQAMinProdFiles {
		t.Fatalf("expected at least %d non-test .go files in %s, got %d", objIDCacheQAMinProdFiles, objIDCacheQAPkgRel, len(prodFiles))
	}

	targets := append([]string(nil), prodFiles...)
	targets = append(targets, objIDCacheQARegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestObjectIDCacheZeroQAAST_OperationalDynamicProof dynamically audits every refactored
// production file in pkg/objectidcache via ASTAuditor.AuditFile.
func TestObjectIDCacheZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := objIDCacheQARepoRoot(t)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, objIDCacheQARefactoredRelPaths)
}

// TestObjectIDCacheZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules fail closed
// on synthetic swallowed-error and oversized-function fixtures written to disk.
func TestObjectIDCacheZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "objidcache_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc removeEntry() error { return nil }\n\nfunc dropErr() {\n\t_ = removeEntry()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "objidcache_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      objIDCacheQABuildOversizedFuncSrc(objIDCacheQAOversizedLineCap),
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
			t.Fatalf("expected blocking %s violation for %s, got %v", tc.wantType, tc.name, violations)
		})
	}
}
