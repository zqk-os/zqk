// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdObjectWave1SelfRelPath       = "pkg/validation/qa/cmd_object_wave1_zero_qa_ast_regression_test.go"
	cmdObjectWave1OversizedLines    = 105
	cmdObjectWave1MaxFuncLinesLimit = 100
)

func cmdObjectWave1ProdRelPaths() []string {
	targets := []string{
		"cmd/zqk/object/inspect.go",
		"cmd/zqk/object/test_helpers.go",
		"cmd/zqk/object/update_helpers.go",
	}
	sort.Strings(targets)
	return targets
}

// TestCmdObjectWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 3 cmd/zqk/object Wave 1 hotspot files plus this regression test itself.
func TestCmdObjectWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := cmdObjectWave1ProdRelPaths()

	auditTargets := make([]string, 0, len(prodTargets)+1)
	auditTargets = append(auditTargets, prodTargets...)
	auditTargets = append(auditTargets, cmdObjectWave1SelfRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

func assertCmdObjectWave1SymbolsAndBounds(t *testing.T, repoRoot string, expectedByFile map[string][]string) {
	t.Helper()

	fset := token.NewFileSet()
	for rel, requiredFuncs := range expectedByFile {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		parsed, err := parser.ParseFile(fset, absPath, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", rel, err)
		}
		found := make(map[string]bool, len(requiredFuncs))
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil {
				continue
			}
			found[fn.Name.Name] = true
			lineCount := fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line
			if lineCount > cmdObjectWave1MaxFuncLinesLimit {
				t.Errorf("%s: function %s exceeds %d-line bound (%d lines)", rel, fn.Name.Name, cmdObjectWave1MaxFuncLinesLimit, lineCount)
			}
		}
		for _, want := range requiredFuncs {
			if !found[want] {
				t.Errorf("%s: expected Wave 1 symbol %q to remain defined", rel, want)
			}
		}
	}
}

// TestCmdObjectWave1ZeroQAAST_OperationalDynamicProof exercises the live Wave 1
// remediation primitives (objects.GetString, logging.LogSwallowedError), checks
// Wave 1 symbol integrity and complexity bounds, and runs live ASTAuditor scans
// over all 3 Wave 1 production hotspots.
func TestCmdObjectWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	sampleObj := map[string]any{
		objects.FieldKeyID: "BLI-WAVE1-001",
		"namespace_id":     "zqk:kernel",
		"updated_at":       "2026-12-25T00:00:00Z",
		"numeric_field":    99,
	}
	if got := objects.GetString(sampleObj, objects.FieldKeyID); got != "BLI-WAVE1-001" {
		t.Fatalf("objects.GetString(id) = %q, want BLI-WAVE1-001", got)
	}
	if got := objects.GetString(sampleObj, "numeric_field"); got != "" {
		t.Fatalf("objects.GetString(numeric_field) = %q, want empty", got)
	}
	if got := objects.GetString(nil, "namespace_id"); got != "" {
		t.Fatalf("objects.GetString(nil) = %q, want empty", got)
	}

	logging.LogSwallowedError(nil)
	logging.LogSwallowedError(errors.New("synthetic best-effort cleanup error"))

	repoRoot := filepath.Join("..", "..", "..")
	expectedSymbols := map[string][]string{
		"cmd/zqk/object/test_helpers.go":   {"CleanupSharedCLIBinary", "SetupTestEnvironment", "isolateTestEnvVars", "copyTestEnvironmentSpecs"},
		"cmd/zqk/object/update_helpers.go": {"readOptionalFlag", "buildUpdatesMap", "buildRefUpdatesFromAddRemoveFlags", "guardManualStatusUpdate"},
		"cmd/zqk/object/inspect.go":        {"NewInspectCmd", "runInspect", "runPolicyStudio", "extractStorageProfile", "extractOntologyProjection"},
	}
	assertCmdObjectWave1SymbolsAndBounds(t, repoRoot, expectedSymbols)

	auditor := NewASTAuditor()
	for _, rel := range cmdObjectWave1ProdRelPaths() {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		src, readErr := fileutil.ReadFile(absPath)
		if readErr != nil {
			t.Fatalf("ReadFile(%s) failed: %v", rel, readErr)
		}
		violations, auditErr := auditor.AuditSource(rel, src)
		if auditErr != nil {
			t.Fatalf("AuditSource(%s) failed: %v", rel, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("live AuditSource found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestCmdObjectWave1ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic anti-pattern fixtures matching all Wave 1 remediated finding classes.
func TestCmdObjectWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_object_w1_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package cmdobjw1neg\n\nfunc cleanupTemp() error { return nil }\n\nfunc dropErr() {\n\t_ = cleanupTemp()\n}\n",
		},
		{
			name:     "concrete storage parameter",
			fileName: "cmd_object_w1_neg_concrete_storage.go",
			wantType: "abstraction_violation",
			src:      "package cmdobjw1neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc listObjects(sc *storage.StorageContext) bool {\n\treturn sc != nil\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_object_w1_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdObjectWave1OversizedLines),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_object_w1_neg_verbose_map.go",
			wantType: "abstraction_violation",
			src:      "package cmdobjw1neg\n\nfunc readUpdatedAt(obj map[string]any) string {\n\tif v, ok := obj[\"updated_at\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "conditional chain",
			fileName: "cmd_object_w1_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package cmdobjw1neg\n\nfunc pickBranch(mode string) int {\n\tif mode == \"single\" {\n\t\treturn 1\n\t} else if mode == \"list\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "duplicated statements",
			fileName: "cmd_object_w1_neg_dup_stmts.go",
			wantType: ViolationTypeDuplication,
			src: "package cmdobjw1neg\n\n" +
				"func buildAlpha(x int) int {\n\ta := x + 1\n\tb := a * 3\n\tc := b - 2\n\treturn c\n}\n\n" +
				"func buildBeta(x int) int {\n\ta := x + 1\n\tb := a * 3\n\tc := b - 2\n\treturn c\n}\n",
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
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
