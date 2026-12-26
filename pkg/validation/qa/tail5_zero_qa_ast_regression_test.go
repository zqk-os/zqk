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
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestTail5ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file recursively under pkg/studio,
// pkg/ambient, pkg/adapters, pkg/scenario, pkg/agentprompt, and this test file.
func TestTail5ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"pkg/studio",
		"pkg/ambient",
		"pkg/adapters",
		"pkg/scenario",
		"pkg/agentprompt",
	}

	var prodTargets []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := tail5QACollectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodTargets = append(prodTargets, pkgFiles...)
	}

	if len(prodTargets) < 100 {
		t.Fatalf("expected at least 100 production .go files across the 5 tail packages, got %d", len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/tail5_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestTail5ZeroQAAST_OperationalDynamicProof audits all 25 live remediated
// production files across the 5 tail packages with zero errors and zero blocking findings.
func TestTail5ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/adapters/antigravity/layout.go",
		"pkg/adapters/golang/completion_gate.go",
		"pkg/adapters/golang/worktree_build.go",
		"pkg/adapters/huggingface/checkpoint.go",
		"pkg/adapters/huggingface/local_server.go",
		"pkg/adapters/huggingface/status.go",
		"pkg/adapters/ollama/adapter.go",
		"pkg/adapters/openai/adapter.go",
		"pkg/agentprompt/builder.go",
		"pkg/agentprompt/context_scope.go",
		"pkg/agentprompt/policy.go",
		"pkg/agentprompt/skills.go",
		"pkg/agentprompt/task_envelope.go",
		"pkg/agentprompt/task_steps.go",
		"pkg/agentprompt/work_class.go",
		"pkg/ambient/automerge.go",
		"pkg/ambient/eventhub.go",
		"pkg/ambient/heuristics.go",
		"pkg/ambient/holon_lifecycle.go",
		"pkg/ambient/holon_telemetry.go",
		"pkg/ambient/ingest.go",
		"pkg/ambient/intent_stream.go",
		"pkg/ambient/predictive.go",
		"pkg/scenario/apply.go",
		"pkg/studio/ui_server.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestTail5ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// strictly enforced by verifying synthetic violations in temp files trigger
// blocking findings across swallowed errors, DI violations, and oversized functions.
func TestTail5ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runTask() error { return nil }\n\nfunc discardErr() {\n\t_ = runTask()\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "neg_concrete_cas_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc inspect(cas *storage.ContentAddressableStorage) bool {\n\treturn cas != nil\n}\n",
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "neg_di_violation.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openCAS(dir, kind string) any {\n\treturn storage.NewContentAddressableStorage(dir, kind)\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_god_func.go",
			wantType: "abstraction_violation",
			src:      tail5QABuildOversizedFuncFixture(105),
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
			if !tail5QAHasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}

func tail5QACollectProductionGoFiles(t *testing.T, repoRoot, pkgDir string) []string {
	t.Helper()
	rootDir := filepath.Join(repoRoot, pkgDir)
	var files []string
	walkErr := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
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
		t.Fatalf("WalkDir(%s) failed: %v", pkgDir, walkErr)
	}
	return files
}

func tail5QAHasBlockingViolationType(violations []Violation, wantType string) bool {
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return true
		}
	}
	return false
}

func tail5QABuildOversizedFuncFixture(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package neg\n\nfunc oversizedFixture(x int) int {\n")
	for i := 0; i < bodyLines; i++ {
		b.WriteString("\tx += ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString("\n")
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}
