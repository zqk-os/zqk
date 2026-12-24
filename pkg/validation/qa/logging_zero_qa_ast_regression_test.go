// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	loggingQAMinProdFiles      = 22
	loggingQAOversizedFuncRows = 105
)

func loggingQAIsBlockingSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

func loggingQABuildOversizedFunc(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package loggingneg\n\nfunc oversizedLoggingTarget(seed int) int {\n\tacc := seed\n")
	for i := 0; i < bodyLines; i++ {
		b.WriteString("\tacc += ")
		b.WriteString(strconv.Itoa(i % 7))
		b.WriteString("\n")
	}
	b.WriteString("\treturn acc\n}\n")
	return b.String()
}

func loggingQACollectProdFiles(t *testing.T, repoRoot string) []string {
	t.Helper()

	loggingRoot := filepath.Join(repoRoot, "pkg", "logging")
	var prodFiles []string
	walkErr := filepath.WalkDir(loggingRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		prodFiles = append(prodFiles, rel)
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", loggingRoot, walkErr)
	}
	return prodFiles
}

func loggingQAAssertZeroBlocking(t *testing.T, auditor *ASTAuditor, repoRoot, rel string) {
	t.Helper()

	absPath, absErr := filepath.Abs(filepath.Join(repoRoot, rel))
	if absErr != nil {
		t.Fatalf("filepath.Abs(%s) failed: %v", rel, absErr)
	}
	violations, err := auditor.AuditFile(absPath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", rel, err)
	}
	for _, v := range violations {
		if loggingQAIsBlockingSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// TestLoggingZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across all 22 non-test .go files under pkg/logging and this regression guard.
func TestLoggingZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodFiles := loggingQACollectProdFiles(t, repoRoot)
	if len(prodFiles) < loggingQAMinProdFiles {
		t.Fatalf("expected at least %d non-test .go files under pkg/logging, got %d", loggingQAMinProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "logging_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, rel := range auditTargets {
		loggingQAAssertZeroBlocking(t, auditor, repoRoot, rel)
	}
}

// TestLoggingZeroQAAST_OperationalDynamicProof dynamically audits the 7 refactored
// production files under pkg/logging via ASTAuditor.AuditFile.
func TestLoggingZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	refactoredTargets := []string{
		filepath.Join("pkg", "logging", "buffered_flush_registry.go"),
		filepath.Join("pkg", "logging", "decision_context_logger.go"),
		filepath.Join("pkg", "logging", "logger.go"),
		filepath.Join("pkg", "logging", "progress_formatter.go"),
		filepath.Join("pkg", "logging", "progress_logger.go"),
		filepath.Join("pkg", "logging", "rolling_writer.go"),
		filepath.Join("pkg", "logging", "router.go"),
	}

	auditor := NewASTAuditor()
	for _, rel := range refactoredTargets {
		loggingQAAssertZeroBlocking(t, auditor, repoRoot, rel)
	}
}

// TestLoggingZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic swallowed-error, oversized-function, and duplicate-body fixtures.
func TestLoggingZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "logging_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package loggingneg\n\nfunc flushSink() error { return nil }\n\nfunc dropFlushErr() {\n\t_ = flushSink()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "logging_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      loggingQABuildOversizedFunc(loggingQAOversizedFuncRows),
		},
		{
			name:     "identical body duplication",
			fileName: "logging_neg_dup.go",
			wantType: ViolationTypeDuplication,
			src:      "package loggingneg\n\nfunc routeA(v int) int {\n\ta := v + 2\n\tb := a * 3\n\tc := b - 1\n\treturn c\n}\n\nfunc routeB(v int) int {\n\ta := v + 2\n\tb := a * 3\n\tc := b - 1\n\treturn c\n}\n",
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
				if v.Type == tc.wantType && loggingQAIsBlockingSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
