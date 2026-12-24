// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	minDevSeatIOProdFiles     = 18
	devSeatIOGodFuncLineCount = 105
)

var devSeatIOPackageDirs = []string{
	"pkg/zqkdev",
	"pkg/seatworker",
	"pkg/io",
}

var devSeatIORemediatedFiles = []string{
	"pkg/io/diff.go",
	"pkg/io/gateway.go",
	"pkg/seatworker/install.go",
	"pkg/zqkdev/concurrent_generate.go",
	"pkg/zqkdev/generate_command_builders.go",
	"pkg/zqkdev/generate_config_builders.go",
	"pkg/zqkdev/generate_instance_builders.go",
	"pkg/zqkdev/generate_lifecycle_id_list.go",
	"pkg/zqkdev/generate_profile_builders.go",
	"pkg/zqkdev/generate_routing_builders.go",
	"pkg/zqkdev/generate_spec_index.go",
	"pkg/zqkdev/generate_trait_builders.go",
}

func collectDevSeatIOProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	var targets []string
	for _, pkgDir := range devSeatIOPackageDirs {
		absDir := filepath.Join(repoRoot, pkgDir)
		pkgCount := 0
		walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			relPath, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			targets = append(targets, filepath.ToSlash(relPath))
			pkgCount++
			return nil
		})
		if walkErr != nil {
			t.Fatalf("WalkDir(%s) failed: %v", pkgDir, walkErr)
		}
		if pkgCount == 0 {
			t.Fatalf("expected at least 1 production .go file in %s", pkgDir)
		}
	}
	sort.Strings(targets)
	return targets
}

func assertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, repoRoot, relPath string) {
	t.Helper()

	absPath := filepath.Join(repoRoot, filepath.FromSlash(relPath))
	violations, err := auditor.AuditFile(absPath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", relPath, err)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// TestDevSeatIOZeroQAAST_StaticFloorInvariant recursively audits every non-test .go file
// across pkg/zqkdev, pkg/seatworker, and pkg/io plus this regression test file itself,
// asserting zero blocking ASTAuditor findings.
func TestDevSeatIOZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectDevSeatIOProdTargets(t, repoRoot)
	if len(prodTargets) < minDevSeatIOProdFiles {
		t.Fatalf("expected at least %d production .go files across pkg/zqkdev, pkg/seatworker, and pkg/io, got %d", minDevSeatIOProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, "pkg/validation/qa/dev_seat_io_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, rel := range auditTargets {
		assertZeroBlockingASTFindings(t, auditor, repoRoot, rel)
	}
}

// TestDevSeatIOZeroQAAST_OperationalDynamicProof audits all 12 live remediated production
// files across pkg/io, pkg/seatworker, and pkg/zqkdev, confirming each exists, is non-empty,
// and passes ASTAuditor.AuditFile with zero errors and zero blocking findings.
func TestDevSeatIOZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	if len(devSeatIORemediatedFiles) != 12 {
		t.Fatalf("expected 12 remediated production files, got %d", len(devSeatIORemediatedFiles))
	}

	auditor := NewASTAuditor()
	for _, rel := range devSeatIORemediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, statErr := fileutil.Stat(absPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", rel, statErr)
		}
		if info.Size() == 0 {
			t.Errorf("unexpected empty production source file: %s", rel)
		}
		assertZeroBlockingASTFindings(t, auditor, repoRoot, rel)
	}
}

// TestDevSeatIOZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules were not weakened
// by auditing synthetic Go files in t.TempDir() containing deliberate blocking violations
// (swallowed error, direct NewStorageContext instantiation, and oversized god function).
func TestDevSeatIOZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "neg_dev_seat_io_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runTask() error { return nil }\n\nfunc dropErr() {\n\t_ = runTask()\n}\n",
		},
		{
			name:     "direct NewStorageContext",
			fileName: "neg_dev_seat_io_direct_storage_ctx.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_dev_seat_io_god_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(devSeatIOGodFuncLineCount),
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
