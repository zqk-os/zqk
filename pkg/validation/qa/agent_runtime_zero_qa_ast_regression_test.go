// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAuditAgentRuntimeZeroQAASTRegression verifies zero blocking ASTAuditor findings
// across every Go file in pkg/agent, pkg/mcpkeepalive, pkg/agentidle, pkg/agentdelivery,
// and this regression guard itself.
func TestAuditAgentRuntimeZeroQAASTRegression(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")

	packageDirs := []string{
		"pkg/agent",
		"pkg/mcpkeepalive",
		"pkg/agentidle",
		"pkg/agentdelivery",
	}

	var targets []string
	for _, pkgDir := range packageDirs {
		entries, err := fileutil.ReadDir(filepath.Join(repoRoot, pkgDir))
		if err != nil {
			t.Fatalf("ReadDir(%s) failed: %v", pkgDir, err)
		}
		found := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			targets = append(targets, filepath.Join(pkgDir, entry.Name()))
			found++
		}
		if found == 0 {
			t.Fatalf("expected at least one .go file in %s", pkgDir)
		}
	}
	targets = append(targets, "pkg/validation/qa/agent_runtime_zero_qa_ast_regression_test.go")

	for _, rel := range targets {
		violations, err := auditor.AuditFile(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestAuditAgentRuntimeZeroQAASTRegression_NegativeBoundary ensures the AST guard
// fails closed when presented with a synthetic swallowed-error violation.
func TestAuditAgentRuntimeZeroQAASTRegression_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func deliverStub() (int, error) { return 0, nil }",
		"",
		"func badSwallow() {",
		"\t_, _ = deliverStub()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_agent_runtime_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic swallowed error, got violations=%v", violations)
	}
}
