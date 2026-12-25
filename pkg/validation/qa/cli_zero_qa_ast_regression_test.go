// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cliMinProductionFiles = 800
	cliRegressionTestRel  = "pkg/validation/qa/cli_zero_qa_ast_regression_test.go"
)

// TestCLIZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file recursively under pkg/cli plus this regression guard.
func TestCLIZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFiles(t, repoRoot, "pkg/cli")
	if len(prodFiles) < cliMinProductionFiles {
		t.Fatalf("expected at least %d production .go files under pkg/cli, got %d", cliMinProductionFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, cliRegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCLIZeroQAAST_OperationalDynamicProof exercises live refactored pkg/cli surfaces
// and dynamically audits all 25 remediated production files via ASTAuditor.
func TestCLIZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/cli/auto_exec.go",
		"pkg/cli/codegen.go",
		"pkg/cli/command_builder.go",
		"pkg/cli/command_builder_naming.go",
		"pkg/cli/command_spec_builder.go",
		"pkg/cli/command_spec_coverage.go",
		"pkg/cli/command_spec_graph.go",
		"pkg/cli/command_spec_semantic.go",
		"pkg/cli/command_tracker.go",
		"pkg/cli/context_hud.go",
		"pkg/cli/crud_helpers.go",
		"pkg/cli/data_loader.go",
		"pkg/cli/dry_run.go",
		"pkg/cli/fields_output.go",
		"pkg/cli/flag_get.go",
		"pkg/cli/harness.go",
		"pkg/cli/help_builder.go",
		"pkg/cli/id_loader.go",
		"pkg/cli/metrics_store.go",
		"pkg/cli/metrics_store_delta.go",
		"pkg/cli/quick_bundle.go",
		"pkg/cli/rootruntime/logging_bootstrap.go",
		"pkg/cli/timeout_hook_lifecycle.go",
		"pkg/cli/timeout_hook_resettable_timeout.go",
		"pkg/cli/ux/spinner.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)

	verifyCLICommandAndHelpDynamicProof(t)
	verifyCLIMetricsAndRuntimeDynamicProof(t)
}

func verifyCLICommandAndHelpDynamicProof(t *testing.T) {
	t.Helper()

	help := cli.DynamicHelpBuilder("sample short", "Sample command description").
		AddExample("Run sample", "%s sample --tag alpha").
		ExcludeFlag("quiet").
		WithTerminalWidth(80)

	cmd := cli.NewCommandBuilder("sample").
		WithShort("sample short").
		WithHelpBuilder(help).
		AddStringSliceFlag("tag", "t", "Filter tags").
		Build()

	if err := cmd.Flags().Set("tag", "alpha,beta"); err != nil {
		t.Fatalf("Flags().Set failed: %v", err)
	}
	var bag cli.FlagBag
	tags := bag.StringSlice(cmd, "tag")
	if err := bag.Err(); err != nil {
		t.Fatalf("FlagBag.StringSlice failed: %v", err)
	}
	if !slices.Equal(tags, []string{"alpha", "beta"}) {
		t.Fatalf("FlagBag.StringSlice = %v, want [alpha beta]", tags)
	}
	if !strings.Contains(cmd.Long, "Examples:") {
		t.Fatalf("expected built help text to contain Examples section, got %q", cmd.Long)
	}

	equiv := cli.EquivalentCommandIDs("do")
	if !slices.Contains(equiv, "workflow_do") {
		t.Fatalf("EquivalentCommandIDs(do) = %v, want workflow_do", equiv)
	}
	if !cli.DynamicCommandGroup("object_get") || !cli.AdminCommandGroup("utility_clean") {
		t.Fatal("expected DynamicCommandGroup and AdminCommandGroup to classify canonical groups")
	}
}

func verifyCLIMetricsAndRuntimeDynamicProof(t *testing.T) {
	t.Helper()

	tracker := cli.NewCommandExecutionTracker()
	tracker.SetCommand("zqk object list", []string{"--limit", "5"})
	tracker.SetNormalizedCommand("object list")
	tracker.SetOutcome(true, 0, nil, false)
	metric := tracker.ToCommandMetric()
	if metric == nil || metric.NormalizedCmd != "object list" || !metric.Success {
		t.Fatalf("unexpected CommandMetric from tracker: %+v", metric)
	}

	metricsPath := filepath.Join(t.TempDir(), "command_metrics.json")
	store, err := cli.NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore failed: %v", err)
	}
	if err := store.RecordCommandExecution(metric); err != nil {
		t.Fatalf("RecordCommandExecution failed: %v", err)
	}
	allMetrics, err := store.GetAllTimeMetrics()
	if err != nil || len(allMetrics) != 1 {
		t.Fatalf("GetAllTimeMetrics failed: err=%v len=%d", err, len(allMetrics))
	}
	sinceMetrics, err := store.GetMetricsSince(24 * time.Hour)
	if err != nil || len(sinceMetrics) != 1 {
		t.Fatalf("GetMetricsSince failed: err=%v len=%d", err, len(sinceMetrics))
	}

	rootCmd := &cobra.Command{Use: "zqk"}
	profile, _, shouldInit := rootruntime.ResolveFileLoggingConfig(rootCmd, t.TempDir(), []string{"status"})
	if !shouldInit || profile == "" {
		t.Fatalf("ResolveFileLoggingConfig returned shouldInit=%v profile=%q", shouldInit, profile)
	}
}

// TestCLIZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains fail-closed
// on synthetic swallowed-error, long-conditional-chain, and oversized-function fixtures.
func TestCLIZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cli_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runCmd() error { return nil }\n\nfunc dropErr() {\n\t_ = runCmd()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cli_neg_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc selectFormat(v string) int {\n\tif v == \"json\" {\n\t\treturn 1\n\t} else if v == \"yaml\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cli_neg_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
