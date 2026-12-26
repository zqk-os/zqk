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
	"time"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAgentOnboardSearchZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file recursively under pkg/agentonboard and pkg/search,
// plus this regression test file itself.
func TestAgentOnboardSearchZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	pkgDirs := []string{
		"pkg/agentonboard",
		"pkg/search",
	}

	var prodTargets []string
	for _, pkgDir := range pkgDirs {
		pkgFiles := collectProductionGoFiles(t, repoRoot, pkgDir)
		if len(pkgFiles) == 0 {
			t.Fatalf("expected at least 1 production .go file under %s, got 0", pkgDir)
		}
		prodTargets = append(prodTargets, pkgFiles...)
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/agentonboard_search_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestAgentOnboardSearchZeroQAAST_OperationalDynamicProof exercises live pkg/agentonboard
// and pkg/search functionality and verifies all 15 remediated production files pass AST auditing.
func TestAgentOnboardSearchZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/agentonboard/agents_export.go",
		"pkg/agentonboard/prime.go",
		"pkg/agentonboard/run.go",
		"pkg/agentonboard/skills.go",
		"pkg/agentonboard/vendors.go",
		"pkg/search/ast.go",
		"pkg/search/callees.go",
		"pkg/search/compact.go",
		"pkg/search/engine.go",
		"pkg/search/impact.go",
		"pkg/search/index_stats.go",
		"pkg/search/interceptor/compliance_telemetry.go",
		"pkg/search/refs.go",
		"pkg/search/trigram.go",
		"pkg/search/walker.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)

	verifyAgentOnboardDynamicProof(t)
	verifySearchDynamicProof(t)
}

func verifyAgentOnboardDynamicProof(t *testing.T) {
	t.Helper()

	workDir := t.TempDir()
	res, err := agentonboard.Run(agentonboard.Options{
		ProjectRoot:   workDir,
		DryRun:        true,
		SkipSeat:      true,
		SkipSpecsSync: true,
	})
	if err != nil {
		t.Fatalf("agentonboard.Run failed: %v", err)
	}
	if res == nil || res.Status != agentonboard.ResultSuccess {
		t.Fatalf("expected agentonboard success, got %+v", res)
	}

	matRes, matErr := agentonboard.MaterializeKernelSkills(context.Background(), agentonboard.MaterializeSkillsOptions{
		ProjectRoot: workDir,
		DryRun:      true,
	})
	if matErr != nil {
		t.Fatalf("MaterializeKernelSkills failed: %v", matErr)
	}
	if matRes == nil {
		t.Fatalf("expected non-nil MaterializeSkillsResult")
	}

	exportRes, exportErr := agentonboard.ExportHostAgents(context.Background(), agentonboard.ExportAgentsOptions{
		ProjectRoot: workDir,
		Vendor:      agentonboard.VendorClaudeCode,
		DryRun:      true,
	})
	if exportErr != nil {
		t.Fatalf("ExportHostAgents failed: %v", exportErr)
	}
	if exportRes == nil || exportRes.Vendor != agentonboard.VendorClaudeCode {
		t.Fatalf("unexpected ExportAgentsResult: %+v", exportRes)
	}
}

func verifySearchDynamicProof(t *testing.T) {
	t.Helper()

	searchDir := t.TempDir()
	samplePath := filepath.Join(searchDir, "sample.go")
	sampleSrc := "package sample\n\nfunc GreetTarget() string {\n\treturn \"ok\"\n}\n\nfunc RunSample() string {\n\treturn GreetTarget()\n}\n"
	if err := fileutil.WriteFile(samplePath, []byte(sampleSrc), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", samplePath, err)
	}

	engine := search.NewEngine(searchDir)
	searchRes, err := engine.Search(context.Background(), search.SearchOptions{
		Query:        "GreetTarget",
		OutputFormat: "compact",
	})
	if err != nil {
		t.Fatalf("Engine.Search failed: %v", err)
	}
	if searchRes.TotalMatches < 2 || !strings.Contains(search.FormatCompact(searchRes), "GreetTarget") {
		t.Fatalf("unexpected compact search result: %+v", searchRes)
	}

	astMatches, err := search.ASTSearchFile(samplePath, nil, search.SearchOptions{
		Mode:    search.ModeAST,
		Query:   "GreetTarget",
		ASTKind: "func",
	})
	if err != nil || len(astMatches) != 1 {
		t.Fatalf("ASTSearchFile failed: err=%v matches=%+v", err, astMatches)
	}

	callees, err := search.FindCallees(search.CalleeOptions{Root: searchDir, Symbol: "RunSample"})
	if err != nil || len(callees.Callees) == 0 {
		t.Fatalf("FindCallees failed: err=%v callees=%+v", err, callees)
	}

	impact, err := engine.FindImpact(search.ImpactOptions{Root: searchDir, Symbol: "GreetTarget"})
	if err != nil || len(impact.Nodes) == 0 {
		t.Fatalf("FindImpact failed: err=%v impact=%+v", err, impact)
	}

	stats, err := search.ComputePolyglotIndexStats(context.Background(), searchDir, search.PolyglotIndexStatsOptions{})
	if err != nil || stats.TotalFiles != 1 || stats.TotalSymbols < 2 {
		t.Fatalf("ComputePolyglotIndexStats failed: err=%v stats=%+v", err, stats)
	}
	if formatted := search.FormatPolyglotIndexStats(stats); !strings.Contains(formatted, "go") {
		t.Fatalf("expected formatted stats to contain go, got %q", formatted)
	}

	ev := interceptor.ComplianceEvent{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Tool:      "zgrep",
		Compliant: true,
	}
	if err := interceptor.RecordComplianceEvent(searchDir, ev); err != nil {
		t.Fatalf("RecordComplianceEvent failed: %v", err)
	}
	summary, err := interceptor.SummarizeComplianceSince(searchDir, time.Time{})
	if err != nil || summary.TotalSearchInvocations != 1 {
		t.Fatalf("SummarizeComplianceSince failed: err=%v summary=%+v", err, summary)
	}
}

// TestAgentOnboardSearchZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules
// remain strictly enforced by verifying synthetic violations in temp files trigger
// blocking findings across swallowed errors, conditional chains, and oversized functions.
func TestAgentOnboardSearchZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_agentonboard_search_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runCheck() error { return nil }\n\nfunc discardErr() {\n\t_ = runCheck()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "neg_agentonboard_search_cond_chain.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc classify(x int) string {\n\tif x == 1 {\n\t\treturn \"one\"\n\t} else if x == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_agentonboard_search_god_func.go",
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
