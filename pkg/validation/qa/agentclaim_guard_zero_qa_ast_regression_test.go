// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const claimGuardQAOversizedLineCount = 105

func claimGuardQACollectNonTestGoFiles(t *testing.T, repoRoot, pkgRelDir string, minFiles int) []string {
	t.Helper()

	absDir := filepath.Join(repoRoot, pkgRelDir)
	entries, err := fileutil.ReadDir(absDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", absDir, err)
	}

	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, filepath.Join(pkgRelDir, name))
	}

	if len(files) < minFiles {
		t.Fatalf("expected at least %d non-test .go files in %s, got %d", minFiles, pkgRelDir, len(files))
	}
	return files
}

func claimGuardQARemediatedTargets() []string {
	return []string{
		filepath.Join("pkg", "agentclaim", "checkin.go"),
		filepath.Join("pkg", "agentclaim", "claim.go"),
		filepath.Join("pkg", "agentclaim", "ensure.go"),
		filepath.Join("pkg", "agentclaim", "gate.go"),
		filepath.Join("pkg", "agentclaim", "provenance.go"),
		filepath.Join("pkg", "agentclaim", "write_queue.go"),
		filepath.Join("pkg", "guard", "attest.go"),
		filepath.Join("pkg", "guard", "capability_grants.go"),
		filepath.Join("pkg", "guard", "ed25519_key.go"),
		filepath.Join("pkg", "guard", "grants.go"),
		filepath.Join("pkg", "guard", "journal.go"),
		filepath.Join("pkg", "guard", "keys.go"),
	}
}

// TestAgentClaimGuardZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go source file in pkg/agentclaim and pkg/guard plus this test itself.
func TestAgentClaimGuardZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := make([]string, 0, 16)
	auditTargets = append(auditTargets, claimGuardQACollectNonTestGoFiles(t, repoRoot, filepath.Join("pkg", "agentclaim"), 7)...)
	auditTargets = append(auditTargets, claimGuardQACollectNonTestGoFiles(t, repoRoot, filepath.Join("pkg", "guard"), 8)...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "agentclaim_guard_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestAgentClaimGuardZeroQAAST_OperationalDynamicProof verifies live pkg/agentclaim
// fail-closed gate behavior alongside live AST auditing of all 12 remediated production files.
func TestAgentClaimGuardZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediated := claimGuardQARemediatedTargets()
	if len(remediated) != 12 {
		t.Fatalf("expected 12 remediated files across pkg/agentclaim and pkg/guard, got %d", len(remediated))
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediated)

	tmpRoot := t.TempDir()
	decision, err := agentclaim.GateWrite(tmpRoot, "seat-proof", agentclaim.GateOptions{Mode: agentclaim.GateModeDeny})
	if err != nil {
		t.Fatalf("GateWrite failed: %v", err)
	}
	if decision.Allowed {
		t.Fatalf("expected GateWrite without live claim to deny write, got %+v", decision)
	}
	if err := agentclaim.ArmCheckin(tmpRoot, "ATK-PROOF-1", "seat-proof", "agent_task", 5*time.Minute); err != nil {
		t.Fatalf("ArmCheckin failed: %v", err)
	}
	if err := agentclaim.UpsertSeatClaim(tmpRoot, "seat-proof", "ATK-PROOF-1"); err != nil {
		t.Fatalf("UpsertSeatClaim failed: %v", err)
	}
	allowed, err := agentclaim.GateWrite(tmpRoot, "seat-proof", agentclaim.GateOptions{Mode: agentclaim.GateModeDeny})
	if err != nil {
		t.Fatalf("GateWrite after claim failed: %v", err)
	}
	if !allowed.Allowed {
		t.Fatalf("expected GateWrite with live claim to allow write, got %+v", allowed)
	}
	if err := agentclaim.RemoveSeatClaim(tmpRoot, "seat-proof", "ATK-PROOF-1"); err != nil {
		t.Fatalf("RemoveSeatClaim failed: %v", err)
	}
	if err := agentclaim.ClearCheckin(tmpRoot, "ATK-PROOF-1"); err != nil {
		t.Fatalf("ClearCheckin failed: %v", err)
	}
}

// TestAgentClaimGuardZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go files containing swallowed errors, oversized (>100-line) functions, and
// structural duplication so the zero-debt guard cannot pass vacuously.
func TestAgentClaimGuardZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_claim_guard_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc verifyGrant() error { return nil }\n\nfunc dropErr() {\n\t_ = verifyGrant()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_claim_guard_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(claimGuardQAOversizedLineCount),
		},
		{
			name:     "structural duplication",
			fileName: "neg_claim_guard_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package neg\n\nfunc dupA(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\td := c + 4\n\treturn d\n}\n\nfunc dupB(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\td := c + 4\n\treturn d\n}\n",
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteFile(fixturePath, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", fixturePath, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
