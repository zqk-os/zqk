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

const cmdQueryDocmanSemanticValidateMinProdFiles = 20

func collectCmdQueryDocmanSemanticValidateProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	targetDirs := []string{
		filepath.Join("cmd", "zqk", "query"),
		filepath.Join("cmd", "zqk", "docman"),
		filepath.Join("cmd", "zqk", "semantic"),
		filepath.Join("cmd", "zqk", "validate"),
	}

	var relPaths []string
	for _, relDir := range targetDirs {
		absDir := filepath.Join(repoRoot, relDir)
		dirCount := 0
		walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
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
			dirCount++
			return nil
		})
		if walkErr != nil {
			t.Fatalf("WalkDir(%s) failed: %v", absDir, walkErr)
		}
		if dirCount == 0 {
			t.Fatalf("expected at least one production .go file under %s", relDir)
		}
	}

	if len(relPaths) < cmdQueryDocmanSemanticValidateMinProdFiles {
		t.Fatalf("expected at least %d production .go files across target packages, got %d", cmdQueryDocmanSemanticValidateMinProdFiles, len(relPaths))
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestCmdQueryDocmanSemanticValidateZeroQAAST_StaticFloorInvariant enforces zero blocking
// ASTAuditor findings across every non-test .go file in cmd/zqk/query, cmd/zqk/docman,
// cmd/zqk/semantic, cmd/zqk/validate, and this regression test itself.
func TestCmdQueryDocmanSemanticValidateZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := collectCmdQueryDocmanSemanticValidateProdRelPaths(t, repoRoot)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_query_docman_semantic_validate_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdQueryDocmanSemanticValidateZeroQAAST_OperationalDynamicProof dynamically audits
// every remediated production file across the four target CLI packages.
func TestCmdQueryDocmanSemanticValidateZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/docman/docman.go",
		"cmd/zqk/docman/register.go",
		"cmd/zqk/docman/verify.go",
		"cmd/zqk/query/query.go",
		"cmd/zqk/query/query_index_load.go",
		"cmd/zqk/query/repl.go",
		"cmd/zqk/semantic/assess.go",
		"cmd/zqk/semantic/helpers.go",
		"cmd/zqk/semantic/recommend.go",
		"cmd/zqk/validate/agent.go",
		"cmd/zqk/validate/completion.go",
		"cmd/zqk/validate/steward.go",
		"cmd/zqk/validate/tree.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdQueryDocmanSemanticValidateZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor
// fails closed on synthetic Go anti-patterns matching every remediated finding class so the
// zero-debt guard cannot pass vacuously.
func TestCmdQueryDocmanSemanticValidateZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_qdsv_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package negqdsv\n\nfunc runOp() error { return nil }\n\nfunc caller() {\n\t_ = runOp()\n}\n",
		},
		{
			name:     "direct storage factory instantiation",
			fileName: "cmd_qdsv_neg_di.go",
			wantType: "di_violation",
			src:      "package negqdsv\n\nimport \"storage\"\n\nfunc initStore() {\n\t_, err := storage.NewStorageFactory(nil, \".\")\n\t_ = err\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_qdsv_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package negqdsv\n\nfunc pick(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_qdsv_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_qdsv_neg_map.go",
			wantType: "abstraction_violation",
			src:      "package negqdsv\n\nfunc kindOf(node map[string]any) string {\n\tif k, ok := node[\"kind\"].(string); ok && k != \"\" {\n\t\treturn k\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "cmd_qdsv_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package negqdsv\n\nfunc alpha(a string) (string, bool) {\n\tv := a\n\tif v == \"\" {\n\t\tv = \"fallback\"\n\t}\n\tif v == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn v, true\n}\n\nfunc beta(b string) (string, bool) {\n\tv := b\n\tif v == \"\" {\n\t\tv = \"fallback\"\n\t}\n\tif v == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn v, true\n}\n",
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
