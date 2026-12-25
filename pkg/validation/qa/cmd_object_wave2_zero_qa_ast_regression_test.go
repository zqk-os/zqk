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

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdObjectWave2SelfRelPath       = "pkg/validation/qa/cmd_object_wave2_zero_qa_ast_regression_test.go"
	cmdObjectWave2OversizedLines    = 105
	cmdObjectWave2MaxFuncLinesLimit = 100
)

func cmdObjectWave2ProdRelPaths() []string {
	targets := []string{
		"cmd/zqk/object/bulk_update.go",
		"cmd/zqk/object/create_helpers.go",
		"cmd/zqk/object/draft_promote.go",
		"cmd/zqk/object/get.go",
		"cmd/zqk/object/import_cmd.go",
		"cmd/zqk/object/inspect_tui.go",
		"cmd/zqk/object/list.go",
		"cmd/zqk/object/promote.go",
		"cmd/zqk/object/update.go",
		"cmd/zqk/object/wave2_helpers.go",
	}
	sort.Strings(targets)
	return targets
}

// TestCmdObjectWave2ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 9 cmd/zqk/object Wave 2 mid hotspots, wave2_helpers.go,
// and this regression test file itself.
func TestCmdObjectWave2ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := cmdObjectWave2ProdRelPaths()

	auditTargets := make([]string, 0, len(prodTargets)+1)
	auditTargets = append(auditTargets, prodTargets...)
	auditTargets = append(auditTargets, cmdObjectWave2SelfRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

func assertCmdObjectWave2SymbolsAndBounds(t *testing.T, repoRoot string, expectedByFile map[string][]string) {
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
			if lineCount > cmdObjectWave2MaxFuncLinesLimit {
				t.Errorf("%s: function %s exceeds %d-line bound (%d lines)", rel, fn.Name.Name, cmdObjectWave2MaxFuncLinesLimit, lineCount)
			}
		}
		for _, want := range requiredFuncs {
			if !found[want] {
				t.Errorf("%s: expected Wave 2 symbol %q to remain defined", rel, want)
			}
		}
	}
}

// TestCmdObjectWave2ZeroQAAST_OperationalDynamicProof exercises live Wave 2 primitives
// (objects.GetString, logging.LogSwallowedError, pkgctx.GetStorageContext), verifies
// parsed Wave 2 symbol integrity and function complexity bounds, and runs live
// ASTAuditor checks across all Wave 2 production files.
func TestCmdObjectWave2ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	sampleObj := map[string]any{
		objects.FieldKeyID:   "BLI-WAVE2-001",
		objects.FieldKeyKind: objects.KindBacklogItem,
		"non_string":         42,
	}
	if got := objects.GetString(sampleObj, objects.FieldKeyID); got != "BLI-WAVE2-001" {
		t.Fatalf("objects.GetString(id) = %q, want BLI-WAVE2-001", got)
	}
	if got := objects.GetString(sampleObj, "non_string"); got != "" {
		t.Fatalf("objects.GetString(non_string) = %q, want empty", got)
	}

	logging.LogSwallowedError(nil)
	logging.LogSwallowedError(errors.New("synthetic best-effort wave2 error"))

	if sc := pkgctx.GetStorageContext(); sc == nil {
		t.Fatal("pkgctx.GetStorageContext() returned nil")
	}

	repoRoot := filepath.Join("..", "..", "..")
	expectedSymbols := map[string][]string{
		"cmd/zqk/object/list.go":           {"NewListCmd", "runList", "runListSingleKind", "comparePriorityPlanOrder"},
		"cmd/zqk/object/update.go":         {"NewUpdateCmd", "runUpdate", "enforceActivePlanMembership", "enforcePriorityOrder"},
		"cmd/zqk/object/bulk_update.go":    {"NewBulkUpdateCmd", "runBulkUpdate", "runBulkUpdateFromFile", "pruneUnknownFields"},
		"cmd/zqk/object/create_helpers.go": {"RunCreateWithData", "finalizeObjectCreation", "handleKindSynonym", "guardManualStatusOnCreate"},
		"cmd/zqk/object/import_cmd.go":     {"NewImportCmd", "runImport", "writeImportReport"},
		"cmd/zqk/object/draft_promote.go":  {"NewDraftPromoteCmd", "runObjectDraftPromote"},
		"cmd/zqk/object/promote.go":        {"NewPromoteCmd", "runPromote", "promoteObjectIDs", "promoteTarget", "RegisterPromoteCueHook"},
		"cmd/zqk/object/inspect_tui.go":    {"NewInspectTUIModel", "HandleInput", "RunInspectTUI"},
		"cmd/zqk/object/get.go":            {"NewGetCmd", "runGet", "skipObjectGetFieldACL"},
		"cmd/zqk/object/wave2_helpers.go":  {"wave2LogBestEffortErr", "wave2OptionalBoolFlag", "wave2StartActivityHeartbeat"},
	}
	assertCmdObjectWave2SymbolsAndBounds(t, repoRoot, expectedSymbols)

	auditor := NewASTAuditor()
	for _, rel := range cmdObjectWave2ProdRelPaths() {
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

// TestCmdObjectWave2ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// across synthetic blocking violations covering every Wave 2 remediation category so the
// cmd/zqk/object Wave 2 zero-debt guard cannot pass vacuously.
func TestCmdObjectWave2ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error via blank identifier",
			fileName: "obj_wave2_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package objwave2neg\n\nfunc readFlag() (bool, error) { return true, nil }\n\nfunc useFlag() bool {\n\tv, _ := readFlag()\n\treturn v\n}\n",
		},
		{
			name:     "concrete storage parameter abstraction violation",
			fileName: "obj_wave2_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package objwave2neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc listWithConcrete(storageCtx *storage.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "obj_wave2_neg_di.go",
			wantType: "di_violation",
			src:      "package objwave2neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc directStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "obj_wave2_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package objwave2neg\n\nfunc pickBranch(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "obj_wave2_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdObjectWave2OversizedLines),
		},
		{
			name:     "verbose map string extraction",
			fileName: "obj_wave2_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package objwave2neg\n\nfunc getKind(m map[string]any) string {\n\tif v, ok := m[\"kind\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "structural body duplication",
			fileName: "obj_wave2_neg_dup.go",
			wantType: ViolationTypeDuplication,
			src:      "package objwave2neg\n\nfunc stepA(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 1\n\treturn c\n}\n\nfunc stepB(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 1\n\treturn c\n}\n",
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
