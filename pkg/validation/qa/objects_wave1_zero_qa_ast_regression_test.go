// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const objectsWave1OversizedLineCount = 105

func objectsWave1TargetFiles() []string {
	return []string{
		filepath.Join("pkg", "objects", "composition_fields.go"),
		filepath.Join("pkg", "objects", "field_discovery.go"),
		filepath.Join("pkg", "objects", "instance_traits_normalize.go"),
		filepath.Join("pkg", "objects", "kind_mappings_config.go"),
		filepath.Join("pkg", "objects", "kind_mappings_dynamic.go"),
		filepath.Join("pkg", "objects", "kind_synonyms.go"),
		filepath.Join("pkg", "objects", "lifecycle_loader.go"),
		filepath.Join("pkg", "objects", "lifecycle_progress.go"),
		filepath.Join("pkg", "objects", "parsed.go"),
		filepath.Join("pkg", "objects", "prewarm.go"),
		filepath.Join("pkg", "objects", "snapable_config.go"),
	}
}

// TestObjectsWave1ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 11 Wave-1 production files in Tier-0 pkg/objects and this regression guard.
func TestObjectsWave1ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := append([]string(nil), objectsWave1TargetFiles()...)
	auditTargets = append(auditTargets, filepath.Join("pkg", "validation", "qa", "objects_wave1_zero_qa_ast_regression_test.go"))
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

// TestObjectsWave1ZeroQAAST_OperationalDynamicProof audits all 11 live Wave-1
// Tier-0 pkg/objects files via absolute paths and verifies a non-empty clean audit pass.
func TestObjectsWave1ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := objectsWave1TargetFiles()
	if len(targets) != 11 {
		t.Fatalf("expected 11 Wave-1 target files in pkg/objects, got %d", len(targets))
	}

	auditor := NewASTAuditor()
	auditedCount := 0
	for _, rel := range targets {
		absPath, absErr := filepath.Abs(filepath.Join(repoRoot, rel))
		if absErr != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, absErr)
		}
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		auditedCount++
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("operational dynamic audit found blocking violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
	if auditedCount != len(targets) {
		t.Fatalf("expected to audit %d files, audited %d", len(targets), auditedCount)
	}
}

// TestObjectsWave1ZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor actively
// flags oversized functions, swallowed errors, verbose map extractions, and duplicated helpers.
func TestObjectsWave1ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "oversized function",
			fileName: "objects_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(objectsWave1OversizedLineCount),
		},
		{
			name:     "swallowed error discard",
			fileName: "objects_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc loadSpec() error { return nil }\n\nfunc run() {\n\t_ = loadSpec()\n}\n",
		},
		{
			name:     "verbose map extraction",
			fileName: "objects_neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc readKey(m map[string]any) string {\n\tif v, ok := m[\"k\"].(string); ok && v != \"\" {\n\t\treturn v\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "duplicated helper body",
			fileName: "objects_neg_dup_helper.go",
			wantType: "duplication_anti_pattern",
			src: "package neg\n\n" +
				"func getBoolA(m map[string]any, key string) bool {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn false\n\t}\n\tb, ok := v.(bool)\n\treturn ok && b\n}\n\n" +
				"func getBoolB(m map[any]any, key string) bool {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn false\n\t}\n\tb, ok := v.(bool)\n\treturn ok && b\n}\n",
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
