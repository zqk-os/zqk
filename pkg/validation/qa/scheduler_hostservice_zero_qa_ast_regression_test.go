// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	schedulerHostserviceQAMinProdFiles = 7
	schedulerHostserviceQASelfRelPath  = "pkg/validation/qa/scheduler_hostservice_zero_qa_ast_regression_test.go"
)

func schedulerHostserviceQABuildOversizedFunctionFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package hostserviceneg\n\nfunc oversizedHostServiceHandler(x int) int {\n")
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestSchedulerHostserviceZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every non-test Go source file recursively under pkg/scheduler/hostservice
// and this regression test file itself.
func TestSchedulerHostserviceZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, "pkg/scheduler/hostservice")
	if len(prodFiles) < schedulerHostserviceQAMinProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/scheduler/hostservice, got %d", schedulerHostserviceQAMinProdFiles, len(prodFiles))
	}

	targets := append([]string(nil), prodFiles...)
	targets = append(targets, schedulerHostserviceQASelfRelPath)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestSchedulerHostserviceZeroQAAST_OperationalDynamicProof executes live ASTAuditor.AuditFile
// across all 5 remediated production files in pkg/scheduler/hostservice, confirming zero blocking findings.
func TestSchedulerHostserviceZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"pkg/scheduler/hostservice/darwin.go",
		"pkg/scheduler/hostservice/linux.go",
		"pkg/scheduler/hostservice/mesh_seat_worker.go",
		"pkg/scheduler/hostservice/registry.go",
		"pkg/scheduler/hostservice/wrangler.go",
	}

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestSchedulerHostserviceZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, long conditional chains, and oversized
// (>100-line) functions so the pkg/scheduler/hostservice zero-debt guard cannot pass vacuously.
func TestSchedulerHostserviceZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "hostservice_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package hostserviceneg\n\nfunc stopUnit() error { return nil }\n\nfunc ignoreStop() {\n\t_ = stopUnit()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "hostservice_neg_long_chain.go",
			wantType: "abstraction_violation",
			src:      "package hostserviceneg\n\nfunc classifyUnit(code int) string {\n\tif code == 1 {\n\t\treturn \"one\"\n\t} else if code == 2 {\n\t\treturn \"two\"\n\t} else if code == 3 {\n\t\treturn \"three\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "hostservice_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      schedulerHostserviceQABuildOversizedFunctionFixture(110),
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
