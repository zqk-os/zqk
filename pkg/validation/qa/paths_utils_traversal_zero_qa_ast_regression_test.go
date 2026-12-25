// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/traversal"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var pathsUtilsTraversalQARemediatedRelPaths = []string{
	"pkg/paths/agent_worktree.go",
	"pkg/paths/brand_aliases.go",
	"pkg/paths/cli_command_name.go",
	"pkg/paths/discover.go",
	"pkg/paths/product_cli.go",
	"pkg/paths/project_root.go",
	"pkg/paths/resolver.go",
	"pkg/paths/spec_layout.go",
	"pkg/paths/unix_socket.go",
	"pkg/paths/yaml_index.go",
	"pkg/utils/fileutil/atomic_write.go",
	"pkg/utils/fileutil/fs.go",
	"pkg/utils/fileutil/shared_io.go",
	"pkg/utils/syscallutil/flock_consts.go",
	"pkg/traversal/executor.go",
	"pkg/traversal/parser.go",
	"pkg/traversal/persisted_query_index.go",
	"pkg/traversal/planner.go",
	"pkg/traversal/query_index_fingerprint.go",
}

// TestPathsUtilsTraversalZeroQAAST_StaticFloorInvariant enforces zero blocking
// ASTAuditor findings across all production .go files recursively under
// pkg/paths, pkg/utils, pkg/traversal, and this regression test file.
func TestPathsUtilsTraversalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := pathsUtilsTraversalQARepoRoot()
	pkgDirs := []string{
		"pkg/paths",
		"pkg/utils",
		"pkg/traversal",
	}

	var relPaths []string
	for _, pkgDir := range pkgDirs {
		relPaths = append(relPaths, pathsUtilsTraversalQACollectProdRelPaths(t, repoRoot, pkgDir)...)
	}
	if len(relPaths) < 50 {
		t.Fatalf("expected at least 50 production .go files across pkg/paths, pkg/utils, pkg/traversal; got %d", len(relPaths))
	}

	relPaths = append(relPaths, "pkg/validation/qa/paths_utils_traversal_zero_qa_ast_regression_test.go")
	sort.Strings(relPaths)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, relPaths)
}

// TestPathsUtilsTraversalZeroQAAST_OperationalDynamicProof exercises live
// functionality across pkg/paths, pkg/utils/fileutil, and pkg/traversal while
// verifying ASTAuditor reports zero blocking findings on all 19 remediated files.
func TestPathsUtilsTraversalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	runtimeFile := paths.AgentRuntimeFile(tmpDir, paths.AgentWorkspaceSyncFile)
	if !strings.HasSuffix(runtimeFile, filepath.Join(paths.ProjectDataDir, paths.AgentRuntimeDir, paths.AgentWorkspaceSyncFile)) {
		t.Fatalf("unexpected AgentRuntimeFile path: %q", runtimeFile)
	}

	sampleFile := filepath.Join(tmpDir, "probe.txt")
	if err := fileutil.WriteFile(sampleFile, []byte("ok"), paths.FilePerm644); err != nil {
		t.Fatalf("fileutil.WriteFile failed: %v", err)
	}
	content, err := fileutil.ReadFile(sampleFile)
	if err != nil {
		t.Fatalf("fileutil.ReadFile failed: %v", err)
	}
	if string(content) != "ok" {
		t.Fatalf("unexpected fileutil.ReadFile content: %q", string(content))
	}

	queryAST, err := traversal.ParseZPARQL(`MATCH (n:backlog_item) RETURN n.id AS id;`)
	if err != nil {
		t.Fatalf("traversal.ParseZPARQL failed: %v", err)
	}
	if queryAST == nil || len(queryAST.Patterns) != 1 || len(queryAST.Returns) != 1 {
		t.Fatalf("unexpected parsed query AST: %+v", queryAST)
	}

	repoRoot := pathsUtilsTraversalQARepoRoot()
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, pathsUtilsTraversalQARemediatedRelPaths)
}

// TestPathsUtilsTraversalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor
// rules remain fail-closed when given synthetic Go code with blocking defects.
func TestPathsUtilsTraversalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "put_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package putneg\n\nfunc runProbe() error { return nil }\n\nfunc badCaller() {\n\t_ = runProbe()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "put_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package putneg\n\nfunc pickLabel(v int) string {\n\tif v == 1 {\n\t\treturn \"one\"\n\t} else if v == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "put_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      pathsUtilsTraversalQABuildOversizedFuncFixture(110),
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
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}

func pathsUtilsTraversalQARepoRoot() string {
	return filepath.Join("..", "..", "..")
}

func pathsUtilsTraversalQACollectProdRelPaths(t *testing.T, repoRoot, pkgDir string) []string {
	t.Helper()

	dirAbs := filepath.Join(repoRoot, filepath.FromSlash(pkgDir))
	var relPaths []string
	err := filepath.WalkDir(dirAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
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
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", pkgDir, err)
	}
	return relPaths
}

func pathsUtilsTraversalQABuildOversizedFuncFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package putneg\n\nfunc oversizedExample() int {\n\tsum := 0\n")
	for i := 0; i < lines; i++ {
		b.WriteString("\tsum += ")
		b.WriteString(strconv.Itoa(i % 7))
		b.WriteString("\n")
	}
	b.WriteString("\treturn sum\n}\n")
	return b.String()
}
