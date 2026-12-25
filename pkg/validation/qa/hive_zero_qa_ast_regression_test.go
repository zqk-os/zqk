// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/hive"
	"github.com/zqk-os/zqk/pkg/hive/capability"
	"github.com/zqk-os/zqk/pkg/hive/inbox"
	"github.com/zqk-os/zqk/pkg/hive/media"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	hiveQAMinProdFiles        = 12
	hiveQAOversizedLines      = 105
	hiveQATestSelfRelPath     = "pkg/validation/qa/hive_zero_qa_ast_regression_test.go"
	hiveQABranchCountExceeded = 3
)

func hiveQACollectProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	hiveRoot := filepath.Join(repoRoot, "pkg", "hive")
	var targets []string
	walkErr := filepath.WalkDir(hiveRoot, func(path string, d fs.DirEntry, err error) error {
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
		targets = append(targets, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", hiveRoot, walkErr)
	}
	if len(targets) < hiveQAMinProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/hive, got %d", hiveQAMinProdFiles, len(targets))
	}
	sort.Strings(targets)
	return targets
}

// TestHiveZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file under pkg/hive and this regression test itself.
func TestHiveZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := hiveQACollectProdTargets(t, repoRoot)

	auditTargets := make([]string, 0, len(prodTargets)+1)
	auditTargets = append(auditTargets, prodTargets...)
	auditTargets = append(auditTargets, hiveQATestSelfRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestHiveZeroQAAST_OperationalDynamicProof exercises live pkg/hive components
// (gossip, capability synthesis/authorization, memory & persistent inbox, media guards)
// and verifies clean dynamic AST auditing of all pkg/hive production targets.
func TestHiveZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Gossip protocol round-trip
	gp := hive.NewGossipProtocol("node-qa-1")
	if err := gp.Broadcast(ctx, []byte("ping")); err != nil {
		t.Fatalf("GossipProtocol.Broadcast failed: %v", err)
	}

	// 2. Capability synthesis & authorization
	reg := capability.NewRegistry()
	pipeline := capability.NewSynthesisPipeline(reg)
	allowedCap := capability.StaticCapability{
		CapName:        "hive.qa.probe",
		CapDescription: "QA operational proof capability",
		Allow:          true,
	}
	if err := pipeline.Synthesize(allowedCap, []string{"TST-HIVE-QA-001"}); err != nil {
		t.Fatalf("SynthesisPipeline.Synthesize failed: %v", err)
	}
	if err := capability.Authorize(ctx, reg, "hive.qa.probe", capability.EvalContext{AgentID: "agent-1"}); err != nil {
		t.Fatalf("capability.Authorize failed: %v", err)
	}
	if err := capability.Authorize(ctx, reg, "hive.qa.missing", capability.EvalContext{AgentID: "agent-1"}); !errors.Is(err, capability.ErrPolicyRejected) {
		t.Fatalf("expected ErrPolicyRejected for unknown capability, got %v", err)
	}

	// 3. Persistent inbox lifecycle & replay
	inboxDir := filepath.Join(t.TempDir(), "inbox-state")
	pInbox, err := inbox.NewPersistentInbox(inboxDir)
	if err != nil {
		t.Fatalf("NewPersistentInbox failed: %v", err)
	}
	if err := pInbox.Submit(inbox.TDEEnvelope{ID: "env-qa-1", AgentID: "agent-1", Intent: "verify"}); err != nil {
		t.Fatalf("PersistentInbox.Submit failed: %v", err)
	}
	if err := pInbox.Approve("env-qa-1"); err != nil {
		t.Fatalf("PersistentInbox.Approve failed: %v", err)
	}
	if err := pInbox.Close(); err != nil {
		t.Fatalf("PersistentInbox.Close failed: %v", err)
	}
	replayed, err := inbox.NewPersistentInbox(inboxDir)
	if err != nil {
		t.Fatalf("NewPersistentInbox replay failed: %v", err)
	}
	defer func() {
		if closeErr := replayed.Close(); closeErr != nil {
			t.Errorf("replayed.Close failed: %v", closeErr)
		}
	}()
	gotEnv, err := replayed.Get("env-qa-1")
	if err != nil || gotEnv.Status != inbox.StatusApproved {
		t.Fatalf("expected replayed approved envelope, got env=%+v err=%v", gotEnv, err)
	}

	// 4. Media config validation & live AST check
	if _, err := media.NewFalGenerator("", "", ""); !errors.Is(err, media.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty Fal API key, got %v", err)
	}
	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := hiveQACollectProdTargets(t, repoRoot)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, prodTargets)
}

// TestHiveZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// when presented with synthetic blocking violations across error swallowing,
// oversized functions, long conditional chains, and unmanaged goroutines.
func TestHiveZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "hive_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runSync() error { return nil }\n\nfunc execute() {\n\t_ = runSync()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "hive_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(hiveQAOversizedLines),
		},
		{
			name:     "long conditional chain",
			fileName: "hive_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(n int) string {\n\tif n == 1 {\n\t\treturn \"one\"\n\t} else if n == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "unmanaged goroutine without context",
			fileName: "hive_neg_goroutine.go",
			wantType: "concurrency_violation",
			src:      "package neg\n\nfunc worker() {}\n\nfunc launch() {\n\tgo worker()\n}\n",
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
			t.Fatalf("expected blocking %s violation for %s (branches>%d), got %+v", tc.wantType, tc.name, hiveQABranchCountExceeded-1, violations)
		})
	}
}
