// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func daemonQARepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return root
}

func daemonQAIsBlockingSeverity(severity string) bool {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

func daemonQACollectProdGoFiles(t *testing.T, daemonRoot string) []string {
	t.Helper()

	var prodFiles []string
	err := filepath.WalkDir(daemonRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		prodFiles = append(prodFiles, path)
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", daemonRoot, err)
	}
	sort.Strings(prodFiles)
	return prodFiles
}

func daemonQAAssertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, repoRoot, absPath string) {
	t.Helper()
	relPath, relErr := filepath.Rel(repoRoot, absPath)
	if relErr != nil {
		relPath = absPath
	}
	violations, auditErr := auditor.AuditFile(absPath)
	if auditErr != nil {
		t.Fatalf("AuditFile(%s) failed: %v", relPath, auditErr)
	}
	for _, v := range violations {
		if daemonQAIsBlockingSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

func daemonQABuildOversizedFunctionFixture(lines int) string {
	var b strings.Builder
	b.WriteString("package daemonneg\n\nfunc oversizedDaemonHandler(x int) int {\n")
	for i := 0; i < lines; i++ {
		if _, err := fmt.Fprintf(&b, "\tx += %d\n", i+1); err != nil {
			panic(err)
		}
	}
	b.WriteString("\treturn x\n}\n")
	return b.String()
}

// TestDaemonZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test Go source file recursively under pkg/daemon and this regression test itself.
func TestDaemonZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := daemonQARepoRoot(t)
	daemonRoot := filepath.Join(repoRoot, "pkg", "daemon")
	prodFiles := daemonQACollectProdGoFiles(t, daemonRoot)
	if len(prodFiles) < 24 {
		t.Fatalf("expected at least 24 non-test .go files under pkg/daemon, got %d", len(prodFiles))
	}

	selfPath := filepath.Join(repoRoot, "pkg", "validation", "qa", "daemon_zero_qa_ast_regression_test.go")
	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, selfPath)
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, absPath := range auditTargets {
		daemonQAAssertZeroBlockingASTFindings(t, auditor, repoRoot, absPath)
	}
}

// TestDaemonZeroQAAST_OperationalDynamicProof executes live ASTAuditor.AuditFile across
// all 9 remediated production files in pkg/daemon/overseer, confirming zero blocking findings.
func TestDaemonZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := daemonQARepoRoot(t)
	remediatedFiles := []string{
		filepath.Join("pkg", "daemon", "overseer", "binary_state.go"),
		filepath.Join("pkg", "daemon", "overseer", "hostservice.go"),
		filepath.Join("pkg", "daemon", "overseer", "hostservice_darwin.go"),
		filepath.Join("pkg", "daemon", "overseer", "ipc.go"),
		filepath.Join("pkg", "daemon", "overseer", "process_group.go"),
		filepath.Join("pkg", "daemon", "overseer", "recycle.go"),
		filepath.Join("pkg", "daemon", "overseer", "recycle_unix.go"),
		filepath.Join("pkg", "daemon", "overseer", "resource_telemetry.go"),
		filepath.Join("pkg", "daemon", "overseer", "status_file.go"),
	}

	auditor := NewASTAuditor()
	for _, relPath := range remediatedFiles {
		daemonQAAssertZeroBlockingASTFindings(t, auditor, repoRoot, filepath.Join(repoRoot, relPath))
	}
}

// TestDaemonZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go fixtures containing swallowed errors, oversized (>100-line) functions,
// and identical-body duplication so the pkg/daemon zero-debt guard cannot pass vacuously.
func TestDaemonZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "daemon_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package daemonneg\n\nfunc stopDaemon() error { return nil }\n\nfunc ignoreStop() {\n\t_ = stopDaemon()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "daemon_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      daemonQABuildOversizedFunctionFixture(110),
		},
		{
			name:     "identical body duplication",
			fileName: "daemon_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package daemonneg\n\nfunc probeAlpha(pid int) int {\n\ta := pid + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc probeBeta(pid int) int {\n\ta := pid + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
				if v.Type == tc.wantType && daemonQAIsBlockingSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
