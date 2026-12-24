package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestAuditAuthcredAndZqkSessionTargets verifies zero blocking ASTAuditor findings
// across every Go source and test file in pkg/authcred, pkg/zqksession, and this guard.
func TestAuditAuthcredAndZqkSessionTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")

	var targets []string
	for _, pkgDir := range []string{"pkg/authcred", "pkg/zqksession"} {
		matches, err := filepath.Glob(filepath.Join(repoRoot, pkgDir, "*.go"))
		if err != nil {
			t.Fatalf("glob %s failed: %v", pkgDir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("expected Go files under %s, found none", pkgDir)
		}
		targets = append(targets, matches...)
	}
	targets = append(targets, filepath.Join(repoRoot, "pkg/validation/qa/authcred_zqksession_qa_ast_regression_test.go"))
	sort.Strings(targets)

	for _, target := range targets {
		rel, err := filepath.Rel(repoRoot, target)
		if err != nil {
			rel = target
		}
		violations, err := auditor.AuditFile(target)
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

// TestAuditAuthcredAndZqkSessionTargets_NegativeBoundary ensures ASTAuditor fails closed
// when presented with synthetic swallowed errors and long conditional chains.
func TestAuditAuthcredAndZqkSessionTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func helper() (string, error) { return \"\", nil }",
		"",
		"func badSwallowAndChain(n int) int {",
		"\t_, _ = helper()",
		"\tif n == 1 {",
		"\t\treturn 1",
		"\t} else if n == 2 {",
		"\t\treturn 2",
		"\t} else {",
		"\t\treturn 3",
		"\t}",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_authcred_zqksession_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	var foundSwallow, foundChain bool
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		if v.Type == "error_handling_debt" {
			foundSwallow = true
		}
		if v.Type == "abstraction_violation" {
			foundChain = true
		}
	}
	if !foundSwallow || !foundChain {
		t.Fatalf("expected both swallowed error and conditional chain findings, got violations=%v", violations)
	}
}
