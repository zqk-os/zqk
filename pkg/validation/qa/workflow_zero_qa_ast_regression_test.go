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

// TestWorkflowZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across every production .go file under pkg/workflow and this regression guard.
func TestWorkflowZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	workflowRoot := filepath.Join(repoRoot, "pkg", "workflow")

	var prodFiles []string
	walkErr := filepath.WalkDir(workflowRoot, func(path string, d fs.DirEntry, err error) error {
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
		t.Fatalf("WalkDir(%s) failed: %v", workflowRoot, walkErr)
	}

	const minWorkflowProdFiles = 12
	if len(prodFiles) < minWorkflowProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/workflow, got %d", minWorkflowProdFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "workflow_zero_qa_ast_regression_test.go"))
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, rel := range auditTargets {
		violations, err := auditor.AuditFile(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestWorkflowZeroQAAST_OperationalDynamicProof dynamically audits every live
// refactored production file under pkg/workflow/whatsnext via ASTAuditor.AuditFile.
func TestWorkflowZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	whatsNextTargets := []string{
		filepath.Join("pkg", "workflow", "whatsnext", "cap_cycle.go"),
		filepath.Join("pkg", "workflow", "whatsnext", "kernel_ambience.go"),
		filepath.Join("pkg", "workflow", "whatsnext", "llm_spend.go"),
		filepath.Join("pkg", "workflow", "whatsnext", "materialized_view.go"),
		filepath.Join("pkg", "workflow", "whatsnext", "whatsnext.go"),
	}

	auditor := NewASTAuditor()
	for _, rel := range whatsNextTargets {
		absPath, absErr := filepath.Abs(filepath.Join(repoRoot, rel))
		if absErr != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, absErr)
		}
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("operational dynamic audit found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestWorkflowZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// enforced against synthetic error-swallowing, DI instantiation, and god-function fixtures.
func TestWorkflowZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "workflow_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc persistStage() error { return nil }\n\nfunc run() {\n\t_ = persistStage()\n}\n",
		},
		{
			name:     "direct NewStorageContext instantiation",
			fileName: "workflow_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc query() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "workflow_neg_godfunc.go",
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
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
