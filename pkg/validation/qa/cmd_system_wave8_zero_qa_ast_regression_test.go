// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cmdSystemWave8RegressionTestRel = "pkg/validation/qa/cmd_system_wave8_zero_qa_ast_regression_test.go"

func cmdSystemWave8TargetRelPaths() []string {
	return []string{
		"cmd/zqk/system/aggregate_audit.go",
		"cmd/zqk/system/cascade_on_object_change.go",
		"cmd/zqk/system/check_baseline.go",
		"cmd/zqk/system/check_follower.go",
		"cmd/zqk/system/check_hash.go",
		"cmd/zqk/system/check_progress_coordination.go",
		"cmd/zqk/system/check_references_helpers.go",
		"cmd/zqk/system/discovery_coordination.go",
		"cmd/zqk/system/ensure_retention_jobs.go",
		"cmd/zqk/system/hydrate_graph.go",
		"cmd/zqk/system/migrate.go",
		"cmd/zqk/system/migrate_legacy_to_stream.go",
		"cmd/zqk/system/output_results_helpers.go",
		"cmd/zqk/system/setup_async_validation_helpers.go",
		"cmd/zqk/system/spec_auto_fixer_helpers.go",
		"cmd/zqk/system/spec_loader_metrics_analysis.go",
		"cmd/zqk/system/sync_id_prefixes_from_specs.go",
		"cmd/zqk/system/test_drive.go",
		"cmd/zqk/system/upgrade_sync.go",
		"cmd/zqk/system/vet_config.go",
		"cmd/zqk/system/wave8_helpers.go",
		"cmd/zqk/system/whoami_helpers.go",
		"cmd/zqk/system/zqk_expert_skill_template.go",
	}
}

// TestCmdSystemWave8ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 22 Wave 8 cmd/zqk/system files, wave8_helpers.go, and this regression test.
func TestCmdSystemWave8ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append(cmdSystemWave8TargetRelPaths(), cmdSystemWave8RegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSystemWave8ZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor across
// all remediated Wave 8 files and exercises the shared abstractions used across Wave 8.
func TestCmdSystemWave8ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, cmdSystemWave8TargetRelPaths())

	verifyCmdSystemWave8CoreAbstractions(t)
}

func verifyCmdSystemWave8CoreAbstractions(t *testing.T) {
	t.Helper()

	cmd := &cobra.Command{Use: "wave8-probe"}
	cmd.Flags().String("kind", "", "Object kind")
	cmd.Flags().Bool("dry-run", false, "Dry run")
	cmd.Flags().Int("tier", 0, "Validation tier")
	if err := cmd.Flags().Set("kind", "backlog_item"); err != nil {
		t.Fatalf("Flags().Set(kind) failed: %v", err)
	}
	if err := cmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("Flags().Set(dry-run) failed: %v", err)
	}
	if err := cmd.Flags().Set("tier", "2"); err != nil {
		t.Fatalf("Flags().Set(tier) failed: %v", err)
	}

	if got := flagutil.String(cmd, "kind"); got != "backlog_item" {
		t.Fatalf("flagutil.String(kind) = %q, want %q", got, "backlog_item")
	}
	if !flagutil.Bool(cmd, "dry-run") {
		t.Fatalf("flagutil.Bool(dry-run) = false, want true")
	}
	if got := flagutil.Int(cmd, "tier"); got != 2 {
		t.Fatalf("flagutil.Int(tier) = %d, want 2", got)
	}
	if got := flagutil.String(cmd, "absent-flag"); got != "" {
		t.Fatalf("flagutil.String(absent-flag) = %q, want empty", got)
	}

	obj := map[string]any{
		objects.FieldKeyStatus: "active",
		objects.FieldKeyEmail:  "ops@example.com",
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != "active" {
		t.Fatalf("objects.GetString(status) = %q, want %q", got, "active")
	}

	if storageCtx := pkgctx.GetStorageContext(); storageCtx == nil {
		t.Fatalf("pkgctx.GetStorageContext() returned nil")
	}
	if router := coordination.StorageAuditRouterForProject(t.TempDir(), nil); router == nil {
		t.Fatalf("coordination.StorageAuditRouterForProject returned nil")
	}

	logging.LogSwallowedError(errfmt.Errorf("synthetic wave8 best-effort cleanup probe"))
}

// TestCmdSystemWave8ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go violations so the Wave 8 zero-debt guard cannot pass vacuously.
func TestCmdSystemWave8ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_system_wave8_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package syswave8neg\n\nfunc runCmd() error { return nil }\n\nfunc caller() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_system_wave8_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package syswave8neg\n\nfunc pick(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "cmd_system_wave8_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_system_wave8_neg_map.go",
			wantType: "abstraction_violation",
			src:      "package syswave8neg\n\nfunc readEmail(m map[string]any) string {\n\tif v, ok := m[\"email\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "direct storage factory instantiation",
			fileName: "cmd_system_wave8_neg_di.go",
			wantType: "di_violation",
			src:      "package syswave8neg\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc open() {\n\t_, _ = storage.NewStorageFactory(nil, \".\")\n}\n",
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
