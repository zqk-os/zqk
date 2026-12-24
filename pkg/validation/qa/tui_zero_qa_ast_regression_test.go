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

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/tui/tds"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func collectTUIProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	tuiRoot := filepath.Join(repoRoot, "pkg", "tui")
	var relPaths []string
	walkErr := filepath.WalkDir(tuiRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", tuiRoot, walkErr)
	}
	const minTUIProdFiles = 12
	if len(relPaths) < minTUIProdFiles {
		t.Fatalf("expected at least %d production .go files in pkg/tui, got %d", minTUIProdFiles, len(relPaths))
	}
	sort.Strings(relPaths)
	return relPaths
}

func buildTUIOversizedFuncFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package tuineg\n\nfunc renderTooLong(x int) int {\n")
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestTUIZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all non-test .go files under pkg/tui and this regression test file.
func TestTUIZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := collectTUIProdRelPaths(t, repoRoot)
	targets = append(targets, "pkg/validation/qa/tui_zero_qa_ast_regression_test.go")
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestTUIZeroQAAST_OperationalDynamicProof exercises live pkg/tui/tds rendering and
// audits all 9 remediated production files in pkg/tui via ASTAuditor.
func TestTUIZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	tbl := tds.NewTable(80).
		AddColumn("ID", tds.AlignLeft, 10, 1.0).
		AddColumn("STATUS", tds.AlignLeft, 10, 1.0).
		AddRow("BLI-1", "PASS")
	if out := tbl.Render(); !strings.Contains(out, "BLI-1") {
		t.Fatalf("expected tds.Table.Render output to contain row data, got %q", out)
	}
	if badge := tds.Badge("OK"); !strings.Contains(badge, "OK") {
		t.Fatalf("expected tds.Badge output to contain label, got %q", badge)
	}

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/tui/model.go",
		"pkg/tui/model_filters_detail.go",
		"pkg/tui/model_health.go",
		"pkg/tui/model_pm_metrics.go",
		"pkg/tui/tds/table.go",
		"pkg/tui/tui.go",
		"pkg/tui/views.go",
		"pkg/tui/views_health_modal.go",
		"pkg/tui/views_tabs_ops.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestTUIZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go snippets containing blocking qa_ast violations.
func TestTUIZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "tui_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package tuineg\n\nfunc writeScreenBuf() error { return nil }\n\nfunc ignoreWrite() {\n\t_ = writeScreenBuf()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "tui_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildTUIOversizedFuncFixture(110),
		},
		{
			name:     "unmanaged goroutine",
			fileName: "tui_neg_unmanaged_go.go",
			wantType: "concurrency_violation",
			src:      "package tuineg\n\nfunc spawnReader() {\n\tgo func() {}()\n}\n",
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
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
