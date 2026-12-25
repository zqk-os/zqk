// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cmdSystemWave5RegressionTestRel = "pkg/validation/qa/cmd_system_wave5_zero_qa_ast_regression_test.go"

func cmdSystemWave5TargetRelPaths() []string {
	return []string{
		"cmd/zqk/system/analyze_drift_hotspots.go",
		"cmd/zqk/system/audit_milestones.go",
		"cmd/zqk/system/check_impl_autofix.go",
		"cmd/zqk/system/check_impl_integrity.go",
		"cmd/zqk/system/check_table_summary.go",
		"cmd/zqk/system/improvement_report.go",
		"cmd/zqk/system/show_validation_progress_completion.go",
		"cmd/zqk/system/sync_git_hooks.go",
		"cmd/zqk/system/sync_glossary_from_specs.go",
	}
}

// TestCmdSystemWave5ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 9 Plan 221 cmd/zqk/system Wave 5 hotspot files and this regression test.
func TestCmdSystemWave5ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := cmdSystemWave5TargetRelPaths()
	if len(targets) != 9 {
		t.Fatalf("expected 9 Wave 5 target files, got %d", len(targets))
	}
	auditTargets := append(targets, cmdSystemWave5RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSystemWave5ZeroQAAST_OperationalDynamicProof dynamically audits all 9 remediated
// cmd/zqk/system Wave 5 production files and exercises the shared core helpers used by Wave 5.
func TestCmdSystemWave5ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditor := NewASTAuditor()
	assertZeroBlockingASTFindingsForRelPaths(t, auditor, repoRoot, cmdSystemWave5TargetRelPaths())

	verifyCmdSystemWave5CoreAbstractions(t)

	cleanFixture := `package syswave5clean

type casRefresher interface {
	RefreshIfStale()
}

func refreshIfPresent(cas casRefresher) bool {
	if cas == nil {
		return false
	}
	cas.RefreshIfStale()
	return true
}
`
	tmpFile := filepath.Join(t.TempDir(), "cmd_system_wave5_clean_fixture.go")
	if err := fileutil.WriteFile(tmpFile, []byte(cleanFixture), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile clean fixture failed: %v", err)
	}
	assertZeroBlockingASTFindingsForFile(t, auditor, tmpFile, "cmd_system_wave5_clean_fixture.go")
}

func verifyCmdSystemWave5CoreAbstractions(t *testing.T) {
	t.Helper()

	obj := map[string]any{
		objects.FieldKeyID:     "BLI-WAVE5-1",
		objects.FieldKeyStatus: "active",
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != "active" {
		t.Fatalf("objects.GetString(status) = %q, want %q", got, "active")
	}

	if storageCtx := pkgctx.GetStorageContext(); storageCtx == nil {
		t.Fatal("expected non-nil StorageContext from pkgctx.GetStorageContext()")
	}

	cmd := &cobra.Command{Use: "wave5-probe"}
	cmd.Flags().Bool("dry-run", false, "Dry run")
	cmd.Flags().StringSlice("kinds", []string{}, "Kinds")
	cmd.Flags().Int("top", 0, "Top N")
	if err := cmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("Flags().Set(dry-run) failed: %v", err)
	}
	if err := cmd.Flags().Set("kinds", "goal,milestone"); err != nil {
		t.Fatalf("Flags().Set(kinds) failed: %v", err)
	}

	var bag clipkg.FlagBag
	dryRun := bag.Bool(cmd, "dry-run")
	kinds := bag.StringSlice(cmd, "kinds")
	topN := bag.IntOrDefault(cmd, "top", 25)
	if err := bag.Err(); err != nil {
		t.Fatalf("FlagBag failed: %v", err)
	}
	if !dryRun || topN != 25 || !slices.Equal(kinds, []string{"goal", "milestone"}) {
		t.Fatalf("unexpected FlagBag results: dryRun=%v topN=%d kinds=%v", dryRun, topN, kinds)
	}

	logging.LogSwallowedError(errfmt.Errorf("synthetic best-effort close probe"))
}

// TestCmdSystemWave5ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed across all anti-pattern classes eliminated in Plan 221 cmd/zqk/system Wave 5.
func TestCmdSystemWave5ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "sys_wave5_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package sysneg\n\nfunc writeOut() error { return nil }\n\nfunc caller() {\n\t_ = writeOut()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "sys_wave5_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package sysneg\n\nfunc colWidth(n int) int {\n\tif n == 2 {\n\t\treturn 30\n\t} else if n == 3 {\n\t\treturn 45\n\t} else {\n\t\treturn 60\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "sys_wave5_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "concrete storage pointer parameter",
			fileName: "sys_wave5_neg_concrete_param.go",
			wantType: "abstraction_violation",
			src:      "package sysneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc refresh(cas *storage.ContentAddressableStorage) {\n\t_ = cas\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "sys_wave5_neg_map.go",
			wantType: "abstraction_violation",
			src:      "package sysneg\n\nfunc readStatus(m map[string]any) string {\n\tif s, ok := m[\"status\"].(string); ok && s != \"\" {\n\t\treturn s\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "direct CAS instantiation DI violation",
			fileName: "sys_wave5_neg_di_cas.go",
			wantType: "di_violation",
			src:      "package sysneg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc openCAS(dir, kind string) any {\n\treturn storage.NewContentAddressableStorage(dir, kind)\n}\n",
		},
		{
			name:     "direct StorageContext instantiation DI violation",
			fileName: "sys_wave5_neg_di_ctx.go",
			wantType: "di_violation",
			src:      "package sysneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc openCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "structural duplication anti-pattern",
			fileName: "sys_wave5_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package sysneg\n\nfunc stepA() int { return 1 }\nfunc stepB(x int) int { return x + 2 }\nfunc stepC(x int) int { return x * 3 }\n\nfunc runOne() int {\n\ta := stepA()\n\tb := stepB(a)\n\treturn stepC(b)\n}\n\nfunc runTwo() int {\n\ta := stepA()\n\tb := stepB(a)\n\treturn stepC(b)\n}\n",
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
