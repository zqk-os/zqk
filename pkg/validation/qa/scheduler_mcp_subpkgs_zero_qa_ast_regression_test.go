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

var schedMCPSubpkgsQACorePackages = []string{
	"pkg/scheduler/transceiver",
	"pkg/scheduler/clusterstatus",
	"pkg/mcp/ideadapter",
	"pkg/mcp/testing",
}

const (
	schedMCPSubpkgsQAMinProductionFiles = 33
	schedMCPSubpkgsQARegressionTestRel  = "pkg/validation/qa/scheduler_mcp_subpkgs_zero_qa_ast_regression_test.go"
)

func schedMCPSubpkgsQARepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestSchedulerMCPSubpkgsZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test .go file recursively under pkg/scheduler/transceiver,
// pkg/scheduler/clusterstatus, pkg/mcp/ideadapter, pkg/mcp/testing, and this regression test file.
func TestSchedulerMCPSubpkgsZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()
	repoRoot := schedMCPSubpkgsQARepoRoot(t)

	var targets []string
	for _, pkgRel := range schedMCPSubpkgsQACorePackages {
		pkgFiles := collectProductionGoFilesRecursive(t, repoRoot, pkgRel)
		if len(pkgFiles) < 1 {
			t.Fatalf("expected at least 1 production .go file in %s, got 0", pkgRel)
		}
		targets = append(targets, pkgFiles...)
	}
	if len(targets) < schedMCPSubpkgsQAMinProductionFiles {
		t.Fatalf("expected at least %d production .go files across the 4 subpackages, got %d", schedMCPSubpkgsQAMinProductionFiles, len(targets))
	}

	targets = append(targets, schedMCPSubpkgsQARegressionTestRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestSchedulerMCPSubpkgsZeroQAAST_OperationalDynamicProof audits all 15 live remediated
// production files across the 4 subpackages, confirming zero blocking ASTAuditor findings.
func TestSchedulerMCPSubpkgsZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()
	repoRoot := schedMCPSubpkgsQARepoRoot(t)

	remediatedFiles := []string{
		"pkg/mcp/ideadapter/adapter.go",
		"pkg/mcp/ideadapter/config.go",
		"pkg/mcp/ideadapter/daemon_session.go",
		"pkg/mcp/ideadapter/diag.go",
		"pkg/mcp/testing/executor.go",
		"pkg/mcp/testing/processor_registry.go",
		"pkg/scheduler/clusterstatus/bus.go",
		"pkg/scheduler/transceiver/adapters/http_adapter.go",
		"pkg/scheduler/transceiver/async_router.go",
		"pkg/scheduler/transceiver/defaults.go",
		"pkg/scheduler/transceiver/router.go",
		"pkg/scheduler/transceiver/router_metrics.go",
		"pkg/scheduler/transceiver/rule_validation.go",
		"pkg/scheduler/transceiver/transceiver.go",
		"pkg/scheduler/transceiver/verification.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestSchedulerMCPSubpkgsZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, oversized (>100-line) functions,
// and identical-body duplication so the zero-debt guard cannot pass vacuously.
func TestSchedulerMCPSubpkgsZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "sched_mcp_subpkgs_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package schedmcpneg\n\nfunc runBridge() error { return nil }\n\nfunc ignoreBridge() {\n\t_ = runBridge()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "sched_mcp_subpkgs_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(110),
		},
		{
			name:     "identical body duplication",
			fileName: "sched_mcp_subpkgs_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package schedmcpneg\n\nfunc routeAlpha(n int) int {\n\tx := n + 1\n\ty := x * 2\n\tz := y - 3\n\treturn z\n}\n\nfunc routeBeta(n int) int {\n\tx := n + 1\n\ty := x * 2\n\tz := y - 3\n\treturn z\n}\n",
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
