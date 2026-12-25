// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var cmdTailFinalPackageDirs = []string{
	"cmd/zqk/router",
	"cmd/zqk/plan",
	"cmd/zqk/ontology",
	"cmd/zqk/graph",
	"cmd/zqk/gate",
	"cmd/zqk/contextcmd",
	"cmd/zqk/tray",
	"cmd/zqk/spec",
	"cmd/zqk/intake",
	"cmd/zqk/eval",
	"cmd/zqk/bundle",
	"cmd/zqk/mesh",
	"cmd/zqk/inbox",
	"cmd/zqk/capability",
	"cmd/zqk-shim",
	"cmd/zqk/prime",
	"cmd/zqk/pack",
	"cmd/zqk/do",
	"cmd/zqk/sync",
	"cmd/zqk/ops",
	"cmd/zqk/observer",
	"cmd/zqk/io",
	"cmd/zqk/domain",
	"cmd/zqk/autopilot",
}

// TestCmdTailFinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test .go file in all 24 cmd/ tail packages and this
// regression test file.
func TestCmdTailFinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	var prodTargets []string
	for _, pkgDir := range cmdTailFinalPackageDirs {
		pkgFiles := tail5QACollectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodTargets = append(prodTargets, pkgFiles...)
	}

	if len(prodTargets) < 40 {
		t.Fatalf("expected at least 40 production .go files across the 24 tail packages, got %d", len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_tail_final_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdTailFinalZeroQAAST_OperationalDynamicProof verifies all 29 remediated
// production files across the 24 cmd/ tail packages pass ASTAuditor with zero
// blocking findings.
func TestCmdTailFinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk-shim/main.go",
		"cmd/zqk/autopilot/autopilot.go",
		"cmd/zqk/bundle/bundle.go",
		"cmd/zqk/capability/capability.go",
		"cmd/zqk/contextcmd/context.go",
		"cmd/zqk/do/do.go",
		"cmd/zqk/domain/domain.go",
		"cmd/zqk/eval/parity_reduce.go",
		"cmd/zqk/gate/gate.go",
		"cmd/zqk/gate/reject.go",
		"cmd/zqk/gate/stage.go",
		"cmd/zqk/graph/export.go",
		"cmd/zqk/inbox/list.go",
		"cmd/zqk/intake/intake.go",
		"cmd/zqk/io/fetch.go",
		"cmd/zqk/mesh/lease.go",
		"cmd/zqk/mesh/mesh.go",
		"cmd/zqk/observer/observer.go",
		"cmd/zqk/ontology/import_cmd.go",
		"cmd/zqk/ops/level_up.go",
		"cmd/zqk/pack/pack.go",
		"cmd/zqk/plan/branch.go",
		"cmd/zqk/prime/prime.go",
		"cmd/zqk/router/router.go",
		"cmd/zqk/spec/fields.go",
		"cmd/zqk/spec/get.go",
		"cmd/zqk/spec/spec.go",
		"cmd/zqk/sync/all.go",
		"cmd/zqk/tray/tray.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdTailFinalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails
// closed on synthetic Go violations representing the debt classes eliminated in
// Plan 207 so the regression guard cannot pass vacuously.
func TestCmdTailFinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_tail_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package cmdtailneg\n\nfunc runCmd() error { return nil }\n\nfunc caller() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "direct storage context DI violation",
			fileName: "cmd_tail_neg_di.go",
			wantType: "di_violation",
			src:      "package cmdtailneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc openCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_tail_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package cmdtailneg\n\nfunc readKind(m map[string]any) string {\n\tif v, ok := m[\"kind\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_tail_neg_godfunc.go",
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
