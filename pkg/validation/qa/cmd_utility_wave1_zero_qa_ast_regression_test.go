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
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cmdUtilityWave1RegressionTestRel = "pkg/validation/qa/cmd_utility_wave1_zero_qa_ast_regression_test.go"

func cmdUtilityWave1TargetRelPaths() []string {
	return []string{
		"cmd/zqk/utility/config_file_watcher.go",
		"cmd/zqk/utility/scenario_builder_data_loader_layers.go",
		"cmd/zqk/utility/scenario_builder_data_loader_prepare.go",
		"cmd/zqk/utility/scenario_builder_helpers_builder.go",
		"cmd/zqk/utility/scenario_builder_helpers_flags.go",
		"cmd/zqk/utility/scenario_builder_infrastructure_config.go",
	}
}

// TestCmdUtilityWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 6 Wave 1 cmd/zqk/utility hotspot files and this regression test.
func TestCmdUtilityWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append(cmdUtilityWave1TargetRelPaths(), cmdUtilityWave1RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdUtilityWave1ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor across
// all 6 remediated Wave 1 files and exercises the shared core helpers used by Wave 1.
func TestCmdUtilityWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, cmdUtilityWave1TargetRelPaths())

	verifyWave1CoreAbstractionsDynamicProof(t)
}

func verifyWave1CoreAbstractionsDynamicProof(t *testing.T) {
	t.Helper()

	obj := map[string]any{
		objects.FieldKeyKind:   "goal",
		objects.FieldKeyID:     "GOAL-001",
		objects.FieldKeyStatus: "proposed",
	}
	if got := objects.GetString(obj, objects.FieldKeyKind); got != "goal" {
		t.Fatalf("objects.GetString(kind) = %q, want %q", got, "goal")
	}
	if got := objects.GetString(obj, "missing_key"); got != "" {
		t.Fatalf("objects.GetString(missing_key) = %q, want empty", got)
	}

	cmd := &cobra.Command{Use: "scenario-builder-probe"}
	cmd.Flags().StringSlice("kinds", []string{}, "Object kinds")
	cmd.Flags().String("change-policy", "", "Change policy")
	if err := cmd.Flags().Set("kinds", "goal,milestone"); err != nil {
		t.Fatalf("Flags().Set(kinds) failed: %v", err)
	}

	var bag clipkg.FlagBag
	kinds := bag.StringSlice(cmd, "kinds")
	policy := bag.StringTrimmedOrDefault(cmd, "change-policy", "include")
	if err := bag.Err(); err != nil {
		t.Fatalf("FlagBag failed: %v", err)
	}
	if !slices.Equal(kinds, []string{"goal", "milestone"}) {
		t.Fatalf("FlagBag.StringSlice(kinds) = %v, want [goal milestone]", kinds)
	}
	if policy != "include" {
		t.Fatalf("FlagBag.StringTrimmedOrDefault(change-policy) = %q, want %q", policy, "include")
	}

	logging.LogSwallowedError(errfmt.Errorf("synthetic best-effort cleanup probe"))
}

// TestCmdUtilityWave1ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go violations so the Wave 1 zero-debt guard cannot pass vacuously.
func TestCmdUtilityWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_utility_wave1_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package utilityneg\n\nfunc runCmd() error { return nil }\n\nfunc caller() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_utility_wave1_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package utilityneg\n\nfunc pick(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_utility_wave1_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_utility_wave1_neg_map.go",
			wantType: "abstraction_violation",
			src:      "package utilityneg\n\nfunc readKind(m map[string]any) string {\n\tif v, ok := m[\"kind\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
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
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
