// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cmdUtilityWave2FinalExpectedCount    = 18
	cmdUtilityWave2FinalRegressionRel    = "pkg/validation/qa/cmd_utility_wave2_final_zero_qa_ast_regression_test.go"
	cmdUtilityWave2FinalOversizedLineCap = 108
)

var cmdUtilityWave2FinalRemediatedRelPaths = []string{
	"cmd/zqk/utility/migrate.go",
	"cmd/zqk/utility/scenario_builder_build.go",
	"cmd/zqk/utility/scenario_builder_commands.go",
	"cmd/zqk/utility/scenario_builder_config.go",
	"cmd/zqk/utility/scenario_builder_copy.go",
	"cmd/zqk/utility/scenario_builder_copy_helpers.go",
	"cmd/zqk/utility/scenario_builder_create_helpers.go",
	"cmd/zqk/utility/scenario_builder_data_loader.go",
	"cmd/zqk/utility/scenario_builder_data_loader_dependency.go",
	"cmd/zqk/utility/scenario_builder_data_loader_pipeline.go",
	"cmd/zqk/utility/scenario_builder_data_loader_references.go",
	"cmd/zqk/utility/scenario_builder_event_subscriber.go",
	"cmd/zqk/utility/scenario_builder_infrastructure.go",
	"cmd/zqk/utility/scenario_builder_infrastructure_generators.go",
	"cmd/zqk/utility/scenario_builder_lifecycle_creator.go",
	"cmd/zqk/utility/scenario_builder_scenario.go",
	"cmd/zqk/utility/validate_yaml.go",
	"cmd/zqk/utility/version.go",
}

func cmdUtilityWave2FinalRepoRoot(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return repoRoot
}

// TestCmdUtilityWave2FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 18 Wave 2 FINAL production files in cmd/zqk/utility and this regression test.
func TestCmdUtilityWave2FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	if len(cmdUtilityWave2FinalRemediatedRelPaths) != cmdUtilityWave2FinalExpectedCount {
		t.Fatalf("expected %d Wave 2 rel paths, got %d", cmdUtilityWave2FinalExpectedCount, len(cmdUtilityWave2FinalRemediatedRelPaths))
	}

	repoRoot := cmdUtilityWave2FinalRepoRoot(t)
	targets := append([]string(nil), cmdUtilityWave2FinalRemediatedRelPaths...)
	targets = append(targets, cmdUtilityWave2FinalRegressionRel)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestCmdUtilityWave2FinalZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor.AuditFile
// on every remediated Wave 2 file in cmd/zqk/utility and asserts zero blocking findings.
func TestCmdUtilityWave2FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := cmdUtilityWave2FinalRepoRoot(t)
	auditor := NewASTAuditor()
	for _, rel := range cmdUtilityWave2FinalRemediatedRelPaths {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unexpected blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestCmdUtilityWave2FinalZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures covering swallowed errors, oversized functions, direct storage
// instantiation, long conditional chains, and verbose map type assertions.
func TestCmdUtilityWave2FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_utility_wave2_neg_swallowed.go",
			wantType: "error_handling_debt",
			src:      "package utilityneg\n\nfunc syncOut() error { return nil }\n\nfunc dropErr() {\n\t_ = syncOut()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_utility_wave2_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdUtilityWave2FinalOversizedLineCap),
		},
		{
			name:     "direct storage instantiation DI violation",
			fileName: "cmd_utility_wave2_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package utilityneg\n\nimport \"context\"\n\nfunc openFactory(ctx context.Context, root string, storage any) any {\n\treturn storage.NewStorageFactory(ctx, root)\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_utility_wave2_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package utilityneg\n\nfunc pickSource(a, b bool) int {\n\tif a {\n\t\treturn 1\n\t} else if b {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "verbose map type assertion",
			fileName: "cmd_utility_wave2_neg_verbose_map_assert.go",
			wantType: "abstraction_violation",
			src:      "package utilityneg\n\nfunc extractID(m map[string]any) string {\n\tif v, ok := m[\"id\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
	}

	tmpDir := t.TempDir()
	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteStandardFile(fixturePath, []byte(tc.src)); err != nil {
				t.Fatalf("WriteStandardFile(%s) failed: %v", fixturePath, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", fixturePath, err)
			}
			for _, v := range violations {
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
