// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdNewCallbackMinNewFiles      = 6
	cmdNewCallbackMinCallbackFiles = 25
	cmdNewCallbackOversizedLines   = 105
)

func cmdNewCallbackCollectProdFiles(t *testing.T, repoRoot string, pkgRelDir string, minFiles int) []string {
	t.Helper()

	absDir := filepath.Join(repoRoot, filepath.FromSlash(pkgRelDir))
	var collected []string
	err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		collected = append(collected, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", pkgRelDir, err)
	}
	if len(collected) < minFiles {
		t.Fatalf("expected at least %d production .go files under %s, got %d", minFiles, pkgRelDir, len(collected))
	}
	sort.Strings(collected)
	return collected
}

// TestCmdNewCallbackZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file in cmd/zqk/new and cmd/zqk/callback and this regression guard itself.
func TestCmdNewCallbackZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := cmdNewCallbackCollectProdFiles(t, repoRoot, "cmd/zqk/new", cmdNewCallbackMinNewFiles)
	targets = append(targets, cmdNewCallbackCollectProdFiles(t, repoRoot, "cmd/zqk/callback", cmdNewCallbackMinCallbackFiles)...)
	targets = append(targets, "pkg/validation/qa/cmd_new_callback_zero_qa_ast_regression_test.go")
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdNewCallbackZeroQAAST_OperationalDynamicProof audits all 9 remediated production files
// across cmd/zqk/new and cmd/zqk/callback directly through a fresh ASTAuditor pass.
func TestCmdNewCallbackZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/new/mint_promote.go",
		"cmd/zqk/new/new.go",
		"cmd/zqk/new/new_helpers.go",
		"cmd/zqk/new/output.go",
		"cmd/zqk/callback/callback.go",
		"cmd/zqk/callback/processor.go",
		"cmd/zqk/callback/queue.go",
		"cmd/zqk/callback/shm_ipc.go",
		"cmd/zqk/callback/work_stealing.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdNewCallbackZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// across synthetic anti-patterns covering all defect classes remediated in cmd/zqk/new and cmd/zqk/callback.
func TestCmdNewCallbackZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_new_cb_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package cmdnewcbneg\n\nfunc writeDraftPointer() error { return nil }\n\nfunc dropErr() {\n\t_ = writeDraftPointer()\n}\n",
		},
		{
			name:     "direct storage factory DI violation",
			fileName: "cmd_new_cb_neg_di.go",
			wantType: "di_violation",
			src:      "package cmdnewcbneg\n\nfunc boot(storage any) {\n\t_ = storage.NewStorageFactory(nil, \".\")\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_new_cb_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package cmdnewcbneg\n\nfunc chooseSlot(dif int64) int {\n\tif dif == 0 {\n\t\treturn 1\n\t} else if dif < 0 {\n\t\treturn -1\n\t} else {\n\t\treturn 0\n\t}\n}\n",
		},
		{
			name:     "verbose map string extraction",
			fileName: "cmd_new_cb_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package cmdnewcbneg\n\nfunc extractRoute(payload map[string]any) string {\n\tif route, ok := payload[\"partition_key\"].(string); ok && route != \"\" {\n\t\treturn route\n\t}\n\treturn \"default\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_new_cb_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdNewCallbackOversizedLines),
		},
		{
			name:     "structural duplication",
			fileName: "cmd_new_cb_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package cmdnewcbneg\n\nfunc routeAlpha(n int) int {\n\tx := n + 10\n\ty := x * 3\n\tz := y - 5\n\tw := z + 7\n\treturn w\n}\n\nfunc routeBeta(n int) int {\n\tx := n + 10\n\ty := x * 3\n\tz := y - 5\n\tw := z + 7\n\treturn w\n}\n",
		},
	}

	auditor := NewASTAuditor()
	baseDir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixturePath := filepath.Join(baseDir, tc.fileName)
			if err := fileutil.WriteFile(fixturePath, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", tc.fileName, err)
			}
			findings, auditErr := auditor.AuditFile(fixturePath)
			if auditErr != nil {
				t.Fatalf("AuditFile(%s) failed: %v", tc.fileName, auditErr)
			}
			for _, f := range findings {
				if f.Type == tc.wantType && isBlockingASTSeverity(f.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, findings)
		})
	}
}
