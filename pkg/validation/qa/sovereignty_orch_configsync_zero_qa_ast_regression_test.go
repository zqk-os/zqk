package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditSovereigntyOrchConfigsyncZeroQAAST verifies zero blocking ASTAuditor findings across
// every Go file in pkg/nodesovereignty, pkg/primaryorch, pkg/configsync, and this regression guard.
func TestAuditSovereigntyOrchConfigsyncZeroQAAST(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")

	packageDirs := []string{
		"pkg/nodesovereignty",
		"pkg/primaryorch",
		"pkg/configsync",
	}

	var targets []string
	for _, dir := range packageDirs {
		matches, err := filepath.Glob(filepath.Join(repoRoot, dir, "*.go"))
		if err != nil {
			t.Fatalf("Glob(%s) failed: %v", dir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("expected at least one .go file in %s", dir)
		}
		targets = append(targets, matches...)
	}
	targets = append(targets, filepath.Join(repoRoot, "pkg/validation/qa/sovereignty_orch_configsync_zero_qa_ast_regression_test.go"))

	for _, target := range targets {
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", target, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", target, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestAuditSovereigntyOrchConfigsyncZeroQAAST_NegativeBoundary ensures ASTAuditor fails closed
// when presented with synthetic error_handling_debt and abstraction_violation defects.
func TestAuditSovereigntyOrchConfigsyncZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	cases := []struct {
		name     string
		filename string
		src      string
		wantType string
	}{
		{
			name:     "swallowed_error_debt",
			filename: "synthetic_sovereignty_error_debt_test.go",
			src: strings.Join([]string{
				"package synthetic",
				"",
				"func work() error { return nil }",
				"",
				"func badSwallow() {",
				"\t_ = work()",
				"}",
			}, "\n"),
			wantType: "error_handling_debt",
		},
		{
			name:     "abstraction_violation_chain",
			filename: "synthetic_configsync_abstraction_test.go",
			src: strings.Join([]string{
				"package synthetic",
				"",
				"func classify(n int) string {",
				"\tif n == 1 {",
				"\t\treturn \"one\"",
				"\t} else if n == 2 {",
				"\t\treturn \"two\"",
				"\t} else {",
				"\t\treturn \"other\"",
				"\t}",
				"}",
			}, "\n"),
			wantType: "abstraction_violation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := auditor.AuditSource(tc.filename, tc.src)
			if err != nil {
				t.Fatalf("AuditSource(%s) failed: %v", tc.filename, err)
			}
			for _, v := range violations {
				if isBlockingASTSeverity(v.Severity) && v.Type == tc.wantType {
					return
				}
			}
			t.Fatalf("expected blocking %q violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
