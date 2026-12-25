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

const cmdMidtailMinProdFiles = 40

// TestCmdMidtailZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test .go file under the 8 mid-tail cmd/zqk packages
// (swarm, attest, automation, precommit, healthchk, feed, rollback, mutate) and
// this regression test itself.
func TestCmdMidtailZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"cmd/zqk/swarm",
		"cmd/zqk/attest",
		"cmd/zqk/automation",
		"cmd/zqk/precommit",
		"cmd/zqk/healthchk",
		"cmd/zqk/feed",
		"cmd/zqk/rollback",
		"cmd/zqk/mutate",
	}

	var prodTargets []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := tail5QACollectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodTargets = append(prodTargets, pkgFiles...)
	}

	if len(prodTargets) < cmdMidtailMinProdFiles {
		t.Fatalf("expected at least %d production .go files across the 8 cmd/zqk mid-tail packages, got %d", cmdMidtailMinProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_midtail_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdMidtailZeroQAAST_OperationalDynamicProof audits all 20 remediated
// production files across the 8 cmd/zqk mid-tail packages with zero errors
// and zero blocking findings.
func TestCmdMidtailZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/attest/attest.go",
		"cmd/zqk/automation/docman_sync_helpers.go",
		"cmd/zqk/automation/lint_bypass_coordination.go",
		"cmd/zqk/automation/lint_bypass_helpers.go",
		"cmd/zqk/feed/bridge_ingest.go",
		"cmd/zqk/feed/bridge_probe.go",
		"cmd/zqk/feed/doctor.go",
		"cmd/zqk/feed/helpers.go",
		"cmd/zqk/feed/result.go",
		"cmd/zqk/healthchk/healthchk.go",
		"cmd/zqk/mutate/mutate.go",
		"cmd/zqk/precommit/attestation.go",
		"cmd/zqk/precommit/precommit.go",
		"cmd/zqk/precommit/write_result.go",
		"cmd/zqk/rollback/rollback.go",
		"cmd/zqk/swarm/dispatch.go",
		"cmd/zqk/swarm/heartbeat.go",
		"cmd/zqk/swarm/init.go",
		"cmd/zqk/swarm/spawn.go",
		"cmd/zqk/swarm/status.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdMidtailZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules
// remain strictly fail-closed across synthetic anti-patterns representative of
// all remediated findings in the 8 mid-tail cmd/zqk packages.
func TestCmdMidtailZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_midtail_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runOp() error { return nil }\n\nfunc caller() {\n\t_ = runOp()\n}\n",
		},
		{
			name:     "direct storage factory DI violation",
			fileName: "cmd_midtail_neg_di_factory.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openFactory(root string) (any, error) {\n\treturn storage.NewStorageFactory(nil, root)\n}\n",
		},
		{
			name:     "direct storage context DI violation",
			fileName: "cmd_midtail_neg_di_ctx.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc makeCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_midtail_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_midtail_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc choose(v int) string {\n\tif v == 1 {\n\t\treturn \"a\"\n\t} else if v == 2 {\n\t\treturn \"b\"\n\t} else {\n\t\treturn \"c\"\n\t}\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_midtail_neg_mapextract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc readMsg(m map[string]any) string {\n\tif msg, ok := m[\"message\"].(string); ok && msg != \"\" {\n\t\treturn msg\n\t}\n\treturn \"\"\n}\n",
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
