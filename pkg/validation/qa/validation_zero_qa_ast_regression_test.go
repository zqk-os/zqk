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

func mustValidationRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("filepath.Abs(..) failed: %v", err)
	}
	return root
}

func assertZeroBlockingASTFindings(t *testing.T, auditor *ASTAuditor, validationRoot, absPath string) {
	t.Helper()
	relPath, relErr := filepath.Rel(validationRoot, absPath)
	if relErr != nil {
		relPath = absPath
	}
	violations, auditErr := auditor.AuditFile(absPath)
	if auditErr != nil {
		t.Fatalf("AuditFile(%s) failed: %v", relPath, auditErr)
	}
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			t.Errorf("unwanted blocking AST finding in pkg/validation/%s [%s/%s] %s: %s", relPath, v.Severity, v.Type, v.Pos, v.Message)
		}
	}
}

// TestValidationZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every production .go file recursively under pkg/validation and this regression test file.
func TestValidationZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	validationRoot := mustValidationRoot(t)
	prodFiles := collectValidationProdGoFiles(t, validationRoot)
	if len(prodFiles) < 80 {
		t.Fatalf("expected at least 80 production .go files under pkg/validation, got %d", len(prodFiles))
	}

	selfPath, err := filepath.Abs("validation_zero_qa_ast_regression_test.go")
	if err != nil {
		t.Fatalf("filepath.Abs(self) failed: %v", err)
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, selfPath)
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, absPath := range auditTargets {
		assertZeroBlockingASTFindings(t, auditor, validationRoot, absPath)
	}
}

func collectValidationProdGoFiles(t *testing.T, validationRoot string) []string {
	t.Helper()

	var prodFiles []string
	err := filepath.WalkDir(validationRoot, func(path string, d fs.DirEntry, walkErr error) error {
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
		t.Fatalf("WalkDir(%s) failed: %v", validationRoot, err)
	}
	return prodFiles
}

// TestValidationZeroQAAST_OperationalDynamicProof runs live ASTAuditor.AuditFile across
// all 17 remediated Tier-0 pkg/validation files confirming 0 errors and 0 blocking findings.
func TestValidationZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	validationRoot := mustValidationRoot(t)
	remediatedFiles := []string{
		"async_validator_queue.go",
		"async_validator_worker.go",
		"effort_wallclock.go",
		"extended_validation.go",
		"go_validator.go",
		"go_validator_custom.go",
		"id_validator_loading.go",
		"namespace_registry.go",
		"ontology_registry.go",
		"output_queue.go",
		"path_discovery.go",
		"paths_config.go",
		"priority_queue.go",
		"state_cache.go",
		"state_cache_fingerprint.go",
		"state_cache_shared.go",
		"type_validator.go",
	}

	auditor := NewASTAuditor()
	for _, relName := range remediatedFiles {
		assertZeroBlockingASTFindings(t, auditor, validationRoot, filepath.Join(validationRoot, relName))
	}
}

// TestValidationZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go files containing swallowed errors, oversized god functions, and identical-body duplication.
func TestValidationZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "val_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package valneg\n\nfunc saveState() error { return nil }\n\nfunc ignoreSave() {\n\t_ = saveState()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "val_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(110),
		},
		{
			name:     "identical body duplication",
			fileName: "val_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package valneg\n\nfunc checkAlpha(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc checkBeta(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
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
