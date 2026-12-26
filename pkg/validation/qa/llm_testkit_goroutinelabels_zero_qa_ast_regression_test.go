// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var llmTestkitGoroutineQAPackages = []string{
	"pkg/llm",
	"pkg/testkit",
	"pkg/goroutinelabels",
}

const (
	llmTestkitGoroutineQAMinProductionFiles = 40
	llmTestkitGoroutineQARegressionTestRel  = "pkg/validation/qa/llm_testkit_goroutinelabels_zero_qa_ast_regression_test.go"
)

func llmTestkitGoroutineQACollectProductionGoFiles(t *testing.T, repoRoot, pkgRel string) []string {
	t.Helper()
	absPkgDir := filepath.Join(repoRoot, pkgRel)
	var files []string
	walkErr := filepath.WalkDir(absPkgDir, func(path string, d fs.DirEntry, err error) error {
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
		t.Fatalf("WalkDir(%s) failed: %v", pkgRel, walkErr)
	}
	sort.Strings(files)
	return files
}

func llmTestkitGoroutineQAResolveRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

func llmTestkitGoroutineQABuildOversizedFunc(lineCount int) string {
	var b strings.Builder
	b.WriteString("package neg\n\nfunc oversizedSample() int {\n\tsum := 0\n")
	for i := 0; i < lineCount; i++ {
		b.WriteString("\tsum += ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString("\n")
	}
	b.WriteString("\treturn sum\n}\n")
	return b.String()
}

// TestLLMTestkitGoroutineLabelsZeroQAAST_StaticFloorInvariant recursively walks every
// non-test .go file across pkg/llm, pkg/testkit, and pkg/goroutinelabels plus this
// regression test file itself, enforcing zero blocking ASTAuditor findings.
func TestLLMTestkitGoroutineLabelsZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()
	repoRoot := llmTestkitGoroutineQAResolveRepoRoot(t)

	var targets []string
	for _, pkgRel := range llmTestkitGoroutineQAPackages {
		pkgFiles := llmTestkitGoroutineQACollectProductionGoFiles(t, repoRoot, pkgRel)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file in %s, got 0", pkgRel)
		}
		targets = append(targets, pkgFiles...)
	}
	if len(targets) < llmTestkitGoroutineQAMinProductionFiles {
		t.Fatalf("expected at least %d production .go files, got %d", llmTestkitGoroutineQAMinProductionFiles, len(targets))
	}

	targets = append(targets, llmTestkitGoroutineQARegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestLLMTestkitGoroutineLabelsZeroQAAST_OperationalDynamicProof verifies live
// representative behavior across pkg/llm, pkg/testkit, and pkg/goroutinelabels.
func TestLLMTestkitGoroutineLabelsZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var mock llm.StaticMockClient
	resp, err := mock.GenerateCompletion(ctx, "ping", "sys")
	if err != nil {
		t.Fatalf("StaticMockClient.GenerateCompletion failed: %v", err)
	}
	if !llm.IsMockFallback(resp) {
		t.Fatalf("expected mock fallback response, got %q", resp)
	}

	var done atomic.Bool
	goroutinelabels.NewGoroutine("qa-dynamic-proof", "verify live goroutine execution").StartSimple(func() {
		done.Store(true)
	})
	if err := testkit.EventuallyWithContext(ctx, time.Millisecond, func(context.Context) (bool, error) {
		return done.Load(), nil
	}); err != nil {
		t.Fatalf("EventuallyWithContext failed waiting for labeled goroutine: %v", err)
	}
}

// TestLLMTestkitGoroutineLabelsZeroQAAST_NegativeAdversarialBoundary verifies
// ASTAuditor fails closed when auditing synthetic files containing blocking qa_ast defects.
func TestLLMTestkitGoroutineLabelsZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc probe() error { return nil }\n\nfunc swallow() {\n\t_ = probe()\n}\n",
		},
		{
			name:     "unmanaged goroutine",
			fileName: "neg_unmanaged_goroutine.go",
			wantType: "concurrency_violation",
			src:      "package neg\n\nfunc launch() {\n\tgo func() {}()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      llmTestkitGoroutineQABuildOversizedFunc(108),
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
