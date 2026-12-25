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

const cmdAppGrantKeystoreQAOversizedLineCount = 105

// TestCmdAppGrantKeystoreZeroQAAST_StaticFloorInvariant enforces zero blocking
// ASTAuditor findings across every non-test Go source file under cmd/zqk/app,
// cmd/zqk/grant, cmd/zqk/keystore, and this regression test file itself.
func TestCmdAppGrantKeystoreZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetDirs := []struct {
		rel      string
		minFiles int
	}{
		{rel: "cmd/zqk/app", minFiles: 15},
		{rel: "cmd/zqk/grant", minFiles: 2},
		{rel: "cmd/zqk/keystore", minFiles: 8},
	}

	var auditTargets []string
	for _, dir := range targetDirs {
		files := collectProductionGoFilesRecursive(t, repoRoot, dir.rel)
		if len(files) < dir.minFiles {
			t.Fatalf("expected at least %d production .go files under %s, got %d", dir.minFiles, dir.rel, len(files))
		}
		auditTargets = append(auditTargets, files...)
	}
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_app_grant_keystore_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdAppGrantKeystoreZeroQAAST_OperationalDynamicProof dynamically audits
// all 15 remediated production files across cmd/zqk/app, cmd/zqk/grant, and
// cmd/zqk/keystore (these cmd packages transitively import pkg/validation/qa, so
// their runtime behavior is verified directly by their own race-checked test suites).
func TestCmdAppGrantKeystoreZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/app/auth.go",
		"cmd/zqk/app/create_command_audit_coordination.go",
		"cmd/zqk/app/join.go",
		"cmd/zqk/app/root_commands.go",
		"cmd/zqk/app/root_hooks.go",
		"cmd/zqk/app/startup_bootstrap.go",
		"cmd/zqk/app/validation_trigger_batch.go",
		"cmd/zqk/grant/capability_grant.go",
		"cmd/zqk/grant/grant.go",
		"cmd/zqk/keystore/create.go",
		"cmd/zqk/keystore/create_helpers.go",
		"cmd/zqk/keystore/issue.go",
		"cmd/zqk/keystore/list.go",
		"cmd/zqk/keystore/rotate_helpers.go",
		"cmd/zqk/keystore/verify.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdAppGrantKeystoreZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor
// fails closed on synthetic Go fixtures containing swallowed errors, direct DI
// instantiation, oversized (>100-line) functions, verbose map extractions, long
// conditional chains, and identical-body duplication so this zero-debt guard
// cannot pass vacuously.
func TestCmdAppGrantKeystoreZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_agk_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package cmdagkneg\n\nfunc runGrant() error { return nil }\n\nfunc ignoreGrant() {\n\t_ = runGrant()\n}\n",
		},
		{
			name:     "direct di instantiation",
			fileName: "cmd_agk_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package cmdagkneg\n\nimport \"github.com/zqk-os/zqk/pkg/federation\"\n\nfunc resolveDirect(root string) string {\n\tm := federation.NewIdentityManager(root)\n\tid, err := m.GetKernelID()\n\tif err != nil {\n\t\treturn \"\"\n\t}\n\treturn id\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_agk_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdAppGrantKeystoreQAOversizedLineCount),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_agk_neg_verbose_map.go",
			wantType: "abstraction_violation",
			src:      "package cmdagkneg\n\nfunc extractKey(m map[string]any) string {\n\tif v, ok := m[\"deadline\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_agk_neg_long_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package cmdagkneg\n\nfunc pickScope(code int) string {\n\tif code == 1 {\n\t\treturn \"app\"\n\t} else if code == 2 {\n\t\treturn \"grant\"\n\t} else {\n\t\treturn \"keystore\"\n\t}\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "cmd_agk_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src: "package cmdagkneg\n\n" +
				"func scoreFirst(n int) int {\n\tx := n + 2\n\ty := x * 3\n\tz := y - 1\n\treturn z\n}\n\n" +
				"func scoreSecond(n int) int {\n\tx := n + 2\n\ty := x * 3\n\tz := y - 1\n\treturn z\n}\n",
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
