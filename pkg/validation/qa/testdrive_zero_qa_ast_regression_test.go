// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"bytes"
	"context"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testdrive"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestTestDriveZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go file in pkg/testdrive and this regression test file itself.
func TestTestDriveZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodDir := filepath.Join(repoRoot, "pkg", "testdrive")
	entries, err := fileutil.ReadDir(prodDir)
	if err != nil {
		t.Fatalf("ReadDir(pkg/testdrive) failed: %v", err)
	}

	var relPaths []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		relPaths = append(relPaths, filepath.ToSlash(filepath.Join("pkg", "testdrive", name)))
	}
	if len(relPaths) < 3 {
		t.Fatalf("expected at least 3 production .go files in pkg/testdrive, got %d", len(relPaths))
	}

	relPaths = append(relPaths, "pkg/validation/qa/testdrive_zero_qa_ast_regression_test.go")
	sort.Strings(relPaths)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, relPaths)
}

// TestTestDriveZeroQAAST_OperationalDynamicProof exercises live pkg/testdrive execution
// across scenario presets and verifies intact 4-stage output and receipt generation.
func TestTestDriveZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	scenarios := []string{
		testdrive.ScenarioAPIService,
		testdrive.ScenarioCLITool,
		testdrive.ScenarioStreamPipeline,
	}

	for _, scenario := range scenarios {
		var out bytes.Buffer
		eng, err := testdrive.NewEngine(testdrive.TestDriveOptions{
			Scenario:       scenario,
			Speed:          testdrive.SpeedInstant,
			NonInteractive: true,
			Writer:         &out,
		})
		if err != nil {
			t.Fatalf("NewEngine(%s) failed: %v", scenario, err)
		}

		report, err := eng.Run(context.Background())
		if err != nil {
			t.Fatalf("Engine.Run(%s) failed: %v", scenario, err)
		}
		if report == nil || !report.Success {
			t.Fatalf("expected successful report for %s, got %+v", scenario, report)
		}
		if len(report.Stages) != 4 || len(report.MintedObjects) != 8 || len(report.SwarmWorkers) != testdrive.DefaultSwarmSeatCount {
			t.Fatalf("unexpected report counts for %s: stages=%d objects=%d workers=%d",
				scenario, len(report.Stages), len(report.MintedObjects), len(report.SwarmWorkers))
		}
		if report.VDSReceiptHash == "" {
			t.Fatalf("expected non-empty VDSReceiptHash for %s", scenario)
		}
		if !strings.Contains(out.String(), "TEST-DRIVE COMPLETED SUCCESSFULLY") {
			t.Fatalf("expected completion banner in output for %s", scenario)
		}
	}
}

func testDriveQABuildOversizedFunctionFixture(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package testdriveneg\n\nfunc oversizedTestDriveFn(x int) int {\n")
	for i := 0; i < bodyLines; i++ {
		b.WriteString("\tx += ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString("\n")
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestTestDriveZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor remains fail-closed
// by verifying synthetic Go fixtures with deliberate blocking violations trigger blocking findings.
func TestTestDriveZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_testdrive_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package testdriveneg\n\nimport (\n\t\"fmt\"\n\t\"io\"\n)\n\nfunc writeLine(w io.Writer) {\n\t_, _ = fmt.Fprintf(w, \"hello\\n\")\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_testdrive_oversized_func.go",
			wantType: "abstraction_violation",
			src:      testDriveQABuildOversizedFunctionFixture(110),
		},
		{
			name:     "identical body duplication",
			fileName: "neg_testdrive_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package testdriveneg\n\nfunc stageAlpha(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc stageBeta(n int) int {\n\ta := n + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
