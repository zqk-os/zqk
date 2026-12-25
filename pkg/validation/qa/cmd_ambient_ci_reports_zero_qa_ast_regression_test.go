// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"
)

var cmdAmbientCIReportsQAPackages = []string{
	"cmd/zqk/ambient",
	"cmd/zqk/ci",
	"cmd/zqk/reports",
}

const (
	cmdAmbientCIReportsMinProdFiles    = 19
	cmdAmbientCIReportsRegressionRel   = "pkg/validation/qa/cmd_ambient_ci_reports_zero_qa_ast_regression_test.go"
	cmdAmbientCIReportsCleanSourceSpec = `package cleanrefactored

import (
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/spf13/cobra"
)

type reportEnv struct {
	storageCtx *storage.StorageContext
}

func readFlagsAndLog(cmd *cobra.Command, obj map[string]any) (string, string, error) {
	var flags clipkg.FlagBag
	preset := flags.String(cmd, "preset")
	if err := flags.Err(); err != nil {
		logging.LogSwallowedError(err)
		return "", "", err
	}
	_ = reportEnv{storageCtx: pkgctx.GetStorageContext()}
	return preset, objects.GetString(obj, objects.FieldKeyOwnerRef), nil
}
`
)

func cmdAmbientCIReportsRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdAmbientCIReportsZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file under cmd/zqk/ambient, cmd/zqk/ci, and
// cmd/zqk/reports, plus this regression guard.
func TestCmdAmbientCIReportsZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := cmdAmbientCIReportsRepoRoot(t)
	var targets []string
	for _, pkgRel := range cmdAmbientCIReportsQAPackages {
		pkgFiles := collectProductionGoFilesRecursive(t, repoRoot, pkgRel)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file in %s, got 0", pkgRel)
		}
		targets = append(targets, pkgFiles...)
	}
	if len(targets) < cmdAmbientCIReportsMinProdFiles {
		t.Fatalf("expected at least %d production .go files across cmd/zqk/{ambient,ci,reports}, got %d", cmdAmbientCIReportsMinProdFiles, len(targets))
	}

	targets = append(targets, cmdAmbientCIReportsRegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdAmbientCIReportsZeroQAAST_OperationalDynamicProof audits all 8 remediated
// production files across cmd/zqk/ambient, cmd/zqk/ci, and cmd/zqk/reports, and
// verifies ASTAuditor accepts the remediated FlagBag/GetString/GetStorageContext idioms.
func TestCmdAmbientCIReportsZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdAmbientCIReportsRepoRoot(t)
	remediatedFiles := []string{
		"cmd/zqk/ambient/daemon.go",
		"cmd/zqk/ambient/wave.go",
		"cmd/zqk/ci/ci.go",
		"cmd/zqk/ci/release_notes.go",
		"cmd/zqk/ci/release_preflight.go",
		"cmd/zqk/reports/forecast.go",
		"cmd/zqk/reports/quick.go",
		"cmd/zqk/reports/reports.go",
	}

	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, remediatedFiles)

	violations, err := auditor.AuditSource("clean_refactored.go", cmdAmbientCIReportsCleanSourceSpec)
	if err != nil {
		t.Fatalf("AuditSource(clean_refactored.go) failed: %v", err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Fatalf("expected zero blocking violations for clean refactored idioms, got %+v", violations)
		}
	}
}

// TestCmdAmbientCIReportsZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed across every violation class eliminated in Plan 202.
func TestCmdAmbientCIReportsZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_acr_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runCmd() error { return nil }\n\nfunc dropErr() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_acr_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(110),
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "cmd_acr_neg_di_storage_ctx.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badDI() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "direct NewStorageFactory DI violation",
			fileName: "cmd_acr_neg_di_storage_factory.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc badFactory() (any, error) {\n\treturn storage.NewStorageFactory(nil, \".\")\n}\n",
		},
		{
			name:     "concrete storage context parameter",
			fileName: "cmd_acr_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc badParam(storageCtx *storage.StorageContext) bool {\n\treturn storageCtx != nil\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_acr_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc readOwner(m map[string]any) string {\n\tif val, ok := m[\"owner\"].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			violations, err := auditor.AuditSource(tc.fileName, tc.src)
			if err != nil {
				t.Fatalf("AuditSource(%s) failed: %v", tc.fileName, err)
			}
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
