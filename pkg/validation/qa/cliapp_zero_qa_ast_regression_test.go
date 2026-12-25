// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"bytes"
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cliappQAOversizedLineCount = 105

// TestCLIAppZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go source file recursively under pkg/cliapp and this test file itself.
func TestCLIAppZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, "pkg/cliapp")
	if len(prodFiles) < 40 {
		t.Fatalf("expected at least 40 production .go files under pkg/cliapp, got %d", len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, "pkg/validation/qa/cliapp_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCLIAppZeroQAAST_OperationalDynamicProof exercises live pkg/cliapp and pkg/cliapp/context
// paths (context derivation, format handlers, permission checking, versioning, and last-draft pointers)
// to verify zero functional regressions after remediation.
func TestCLIAppZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cliappQAVerifyContextAndFormatting(t, ctx)
	cliappQAVerifyPermissionsAndDraftPointer(t, ctx)
}

func cliappQAVerifyContextAndFormatting(t *testing.T, ctx context.Context) {
	t.Helper()

	base := &clictx.Context{Format: "table", ProjectRoot: t.TempDir()}
	derived := base.Derive(map[string]any{
		"format":        "json",
		"priority_plan": "PRI-PROOF",
		"storage": map[string]any{
			"max_page_size":     50,
			"default_page_size": 25,
			"enable_grouping":   true,
			"max_group_size":    10,
		},
	})
	if derived.Format != "json" || derived.PriorityPlan != "PRI-PROOF" || derived.StorageMaxPageSize != 50 {
		t.Fatalf("unexpected derived context: %+v", derived)
	}

	tableHandler := &cliapp.TableFormatHandler{}
	tableBytes, err := tableHandler.Format([]map[string]any{
		{"id": "OBJ-1", "title": "First Item", "status": "active", "kind": "goal"},
	})
	if err != nil || !strings.Contains(string(tableBytes), "OBJ-1") {
		t.Fatalf("TableFormatHandler.Format failed: err=%v out=%q", err, string(tableBytes))
	}

	var streamBuf bytes.Buffer
	if err := (&cliapp.JSONFormatHandler{}).Stream(ctx, map[string]any{"ok": true}, &streamBuf); err != nil {
		t.Fatalf("JSONFormatHandler.Stream failed: %v", err)
	}
	if !strings.Contains(streamBuf.String(), `"ok": true`) {
		t.Fatalf("unexpected JSON stream output: %q", streamBuf.String())
	}

	htmlBytes, err := (&cliapp.HTMLFormatHandler{}).Format("# Heading\n\nBody text")
	if err != nil || !strings.Contains(string(htmlBytes), "<h1>Heading</h1>") {
		t.Fatalf("HTMLFormatHandler.Format failed: err=%v out=%q", err, string(htmlBytes))
	}
}

func cliappQAVerifyPermissionsAndDraftPointer(t *testing.T, ctx context.Context) {
	t.Helper()

	secCtx := &pkgctx.SecurityContext{
		AccountID:   "acct-proof",
		Permissions: []string{"read:*"},
	}
	adapter := cliapp.NewMCPPermissionCheckerAdapter(nil, nil, secCtx)
	if allowed, reason := adapter.CheckFormatPermission(ctx, cliapp.FormatStream); !allowed {
		t.Fatalf("expected FormatStream allowed with read:*, got reason=%q", reason)
	}
	if allowed, reason := adapter.CheckPermission(ctx, "read", "goal"); !allowed {
		t.Fatalf("expected read:goal allowed with read:*, got reason=%q", reason)
	}

	rootCmd := &cobra.Command{Use: "zqk"}
	subCmd := &cobra.Command{Use: "list"}
	rootCmd.AddCommand(subCmd)
	if opType := cliapp.OperationTypeFromCommand(subCmd); opType != "list" {
		t.Fatalf("OperationTypeFromCommand = %q, want %q", opType, "list")
	}

	projRoot := t.TempDir()
	draftFile := filepath.Join(projRoot, "draft.yaml")
	if err := fileutil.WriteFile(draftFile, []byte("kind: goal\ntitle: Proof\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile draft failed: %v", err)
	}
	if err := cliapp.WriteLastDraftPointer(projRoot, cliapp.LastDraftScopeObject, "goal", draftFile); err != nil {
		t.Fatalf("WriteLastDraftPointer failed: %v", err)
	}
	resolved, err := cliapp.ResolveLastDraftFile(projRoot, cliapp.LastDraftScopeObject, "goal")
	if err != nil || resolved != draftFile {
		t.Fatalf("ResolveLastDraftFile = (%q, %v), want %q", resolved, err, draftFile)
	}
	if err := cliapp.ClearLastDraftPointerIfPath(projRoot, draftFile); err != nil {
		t.Fatalf("ClearLastDraftPointerIfPath failed: %v", err)
	}
}

// TestCLIAppZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go fixtures containing swallowed errors, long conditional chains, oversized (>100-line)
// functions, direct DI instantiation, and identical-body duplication so the pkg/cliapp zero-debt
// guard cannot pass vacuously.
func TestCLIAppZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cliapp_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package cliappneg\n\nfunc runCmd() error { return nil }\n\nfunc ignoreCmd() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cliapp_neg_long_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package cliappneg\n\nfunc pickBranch(x int) string {\n\tif x == 1 {\n\t\treturn \"a\"\n\t} else if x == 2 {\n\t\treturn \"b\"\n\t} else {\n\t\treturn \"c\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cliapp_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cliappQAOversizedLineCount),
		},
		{
			name:     "direct di instantiation",
			fileName: "cliapp_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package cliappneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openDirect(root string) {\n\t_, _ = storage.NewFileObjectStorage(root)\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "cliapp_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src: "package cliappneg\n\n" +
				"func renderAlpha(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\n" +
				"func renderBeta(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
