// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const mutationServiceOversizedLineCount = 105

// TestMutationServiceZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test Go source file in pkg/mutation, pkg/service, and this test file.
func TestMutationServiceZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"pkg/mutation",
		"pkg/service",
	}

	var auditTargets []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := collectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		auditTargets = append(auditTargets, pkgFiles...)
	}

	auditTargets = append(auditTargets, "pkg/validation/qa/mutation_service_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestMutationServiceZeroQAAST_OperationalDynamicProof exercises live pkg/mutation and
// pkg/service paths (ZQL parse/preflight/execute, ID key hashing, and launchd/systemd/supervisor
// adapter lifecycle operations) to verify zero functional regressions after remediation.
func TestMutationServiceZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	verifyMutationLivePath(t, ctx)
	verifyServiceAdaptersLivePath(t, ctx)
}

func verifyMutationLivePath(t *testing.T, ctx context.Context) {
	t.Helper()

	script := `
		BEGIN TRANSACTION ISOLATION LEVEL STAGED_SNAPSHOT;
		LET $plan = UPSERT priority_plan {
			title: "Zero AST Verification Plan",
			priority_tier: "P1",
			status: "originated",
			description: "Live mutation execution verification"
		} RETURNING id;
		COMMIT TRANSACTION;
	`
	program, err := mutation.ParseZQL(script)
	if err != nil {
		t.Fatalf("ParseZQL failed: %v", err)
	}
	exec := mutation.NewZQLExecutor(nil)
	receipt, err := exec.Execute(ctx, program)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !receipt.Committed {
		t.Fatalf("expected committed receipt, got committed=false err=%q", receipt.Error)
	}

	cand := &mutation.Mutation{
		Action:     mutation.ActionCreateNode,
		TargetKind: "backlog_item",
		Fields: map[string]any{
			"title":       "Verify preflight",
			"description": "Long enough description for preflight validation",
		},
	}
	preflightReceipt, err := mutation.NewDefaultPreflightValidator().Validate(ctx, cand)
	if err != nil {
		t.Fatalf("Preflight Validate failed: %v", err)
	}
	if !preflightReceipt.Valid {
		t.Fatalf("expected valid preflight receipt, got violations: %+v", preflightReceipt.Violations)
	}
	if key := mutation.BuildIDKey("task-1", cand); !strings.HasPrefix(key, "ik::task-1::") {
		t.Fatalf("unexpected BuildIDKey: %q", key)
	}
	if hash := cand.ResultHashHint(); len(hash) != 64 {
		t.Fatalf("expected 64-char sha256 hex hash, got %q", hash)
	}
}

func verifyServiceAdaptersLivePath(t *testing.T, ctx context.Context) {
	t.Helper()

	spec := service.ServiceSpec{
		ID:          "com.zqk.mutsvc.proof",
		DisplayName: "Mutation Service Proof",
		Executable:  "/usr/bin/true",
	}

	launchd := service.NewLaunchdAdapter()
	launchd.BaseDir = t.TempDir()
	launchd.AvailableFunc = func() bool { return false }
	if !strings.Contains(launchd.PlistContent(spec), spec.ID) {
		t.Fatalf("PlistContent missing service ID %q", spec.ID)
	}
	if err := launchd.Install(ctx, spec); err != nil {
		t.Fatalf("LaunchdAdapter.Install failed: %v", err)
	}
	if st, err := launchd.Status(ctx, spec.ID); err != nil || st.State != service.StateStopped {
		t.Fatalf("LaunchdAdapter.Status = (%+v, %v), want stopped/nil", st, err)
	}
	if err := launchd.Uninstall(ctx, spec.ID); err != nil {
		t.Fatalf("LaunchdAdapter.Uninstall failed: %v", err)
	}

	systemd := service.NewSystemdAdapter(true)
	systemd.UnitDir = t.TempDir()
	systemd.AvailableFunc = func() bool { return false }
	if !strings.Contains(systemd.UnitContent(spec), "Description=Mutation Service Proof") {
		t.Fatalf("UnitContent missing expected Description")
	}
	if err := systemd.Install(ctx, spec); err != nil {
		t.Fatalf("SystemdAdapter.Install failed: %v", err)
	}
	if err := systemd.Uninstall(ctx, spec.ID); err != nil {
		t.Fatalf("SystemdAdapter.Uninstall failed: %v", err)
	}

	sup := service.NewSupervisorAdapter()
	if err := sup.Install(ctx, spec); err != nil {
		t.Fatalf("SupervisorAdapter.Install failed: %v", err)
	}
	if st, err := sup.Status(ctx, spec.ID); err != nil || st.State != service.StateStopped {
		t.Fatalf("SupervisorAdapter.Status = (%+v, %v), want stopped/nil", st, err)
	}
	if err := sup.Uninstall(ctx, spec.ID); err != nil {
		t.Fatalf("SupervisorAdapter.Uninstall failed: %v", err)
	}
}

// TestMutationServiceZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor actively flags
// blocking violations in synthetic Go snippets so the zero-debt guard cannot pass vacuously.
func TestMutationServiceZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "mutsvc_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package mutsvcneg\n\nfunc runMutation() error { return nil }\n\nfunc ignoreMutation() {\n\t_ = runMutation()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "mutsvc_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(mutationServiceOversizedLineCount),
		},
		{
			name:     "duplicated helper body",
			fileName: "mutsvc_neg_dup_helper.go",
			wantType: ViolationTypeDuplication,
			src: "package mutsvcneg\n\n" +
				"func computeAlpha(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func computeBeta(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
