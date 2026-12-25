// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func cmdSystemWave3TargetRelPaths() []string {
	return []string{
		"cmd/zqk/system/agent_onboard.go",
		"cmd/zqk/system/async_check_helpers.go",
		"cmd/zqk/system/auto_fix_helpers_cas.go",
		"cmd/zqk/system/fix_command_executor.go",
		"cmd/zqk/system/launch_assessment.go",
		"cmd/zqk/system/resource_hygiene.go",
	}
}

func collectCmdSystemWave3AuditTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	targets := append([]string{}, cmdSystemWave3TargetRelPaths()...)
	sysDir := filepath.Join(repoRoot, "cmd", "zqk", "system")
	entries, err := fileutil.ReadDir(sysDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", sysDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "wave3_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		targets = append(targets, filepath.ToSlash(filepath.Join("cmd", "zqk", "system", name)))
	}
	sort.Strings(targets)
	return targets
}

// TestCmdSystemWave3ZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across the 6 cmd/zqk/system Wave 3 hotspot production files, any wave3_*.go
// helper files, and this regression test itself.
func TestCmdSystemWave3ZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := collectCmdSystemWave3AuditTargets(t, repoRoot)
	auditTargets = append(auditTargets, "pkg/validation/qa/cmd_system_wave3_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdSystemWave3ZeroQAAST_OperationalDynamicProof dynamically audits all 6 remediated
// cmd/zqk/system Wave 3 hotspot production files individually.
func TestCmdSystemWave3ZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, cmdSystemWave3TargetRelPaths())
}

// TestCmdSystemWave3ZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go anti-patterns matching every remediated finding class so the zero-debt
// guard cannot pass vacuously.
func TestCmdSystemWave3ZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_sys_w3_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package negsysw3\n\nfunc runFix() error { return nil }\n\nfunc invoke() {\n\t_ = runFix()\n}\n",
		},
		{
			name:     "direct storage factory instantiation",
			fileName: "cmd_sys_w3_neg_di.go",
			wantType: "di_violation",
			src:      "package negsysw3\n\nimport \"storage\"\n\nfunc openFactory() error {\n\t_, err := storage.NewStorageFactory(nil, \".\")\n\treturn err\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_sys_w3_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package negsysw3\n\nfunc classifyStage(k int) string {\n\tif k == 1 {\n\t\treturn \"one\"\n\t} else if k == 2 {\n\t\treturn \"two\"\n\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_sys_w3_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_sys_w3_neg_map.go",
			wantType: "abstraction_violation",
			src:      "package negsysw3\n\nfunc extractRole(m map[string]any) string {\n\tif r, ok := m[\"role\"].(string); ok && r != \"\" {\n\t\treturn r\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "structural duplication",
			fileName: "cmd_sys_w3_neg_dup.go",
			wantType: "duplication_anti_pattern",
			src:      "package negsysw3\n\nfunc firstPass(v string) (string, bool) {\n\ts := v\n\tif s == \"\" {\n\t\ts = \"default\"\n\t}\n\tif s == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn s, true\n}\n\nfunc secondPass(v string) (string, bool) {\n\ts := v\n\tif s == \"\" {\n\t\ts = \"default\"\n\t}\n\tif s == \"\" {\n\t\treturn \"\", false\n\t}\n\treturn s, true\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			violations, err := auditor.AuditSource(tc.fileName, tc.src)
			if err != nil {
				t.Fatalf("AuditSource(%s) failed: %v", tc.fileName, err)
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
