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

// TestSwarmZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file recursively under pkg/swarm
// and this regression test file itself.
func TestSwarmZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectProductionGoFiles(t, repoRoot, "pkg/swarm")
	const minSwarmProdFiles = 20
	if len(prodTargets) < minSwarmProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/swarm, got %d", minSwarmProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/swarm_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestSwarmZeroQAAST_OperationalDynamicProof executes live ASTAuditor.AuditFile across
// all 14 remediated production files in pkg/swarm, confirming zero blocking findings
// (pkg/swarm transitively depends on pkg/validation/qa, so live pkg/swarm execution is
// verified by go test -race ./pkg/swarm/...).
func TestSwarmZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/swarm/dispatcher.go",
		"pkg/swarm/engine.go",
		"pkg/swarm/heartbeat.go",
		"pkg/swarm/llm_trace.go",
		"pkg/swarm/mcp_client.go",
		"pkg/swarm/metabolism/engine.go",
		"pkg/swarm/pack/manifest.go",
		"pkg/swarm/pack/seal.go",
		"pkg/swarm/prompts.go",
		"pkg/swarm/remote/resolver.go",
		"pkg/swarm/spawn.go",
		"pkg/swarm/token_tracker.go",
		"pkg/swarm/usage_ingest.go",
		"pkg/swarm/usage_ledger.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestSwarmZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// strictly enforced against synthetic swallowed-error, DI instantiation, and
// oversized-function fixtures so the pkg/swarm zero-debt guard cannot pass vacuously.
func TestSwarmZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "swarm_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package swarmneg\n\nfunc dispatchTask() error { return nil }\n\nfunc dropErr() {\n\t_ = dispatchTask()\n}\n",
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "swarm_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package swarmneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openCAS(dir, kind string) any {\n\treturn storage.NewContentAddressableStorage(dir, kind)\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "swarm_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
				t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
