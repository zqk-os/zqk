package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAuditFifteenUtilityPlatformZeroQAAST verifies zero blocking ASTAuditor
// findings across every Go file in the 15 utility & platform packages
// (evolution, systemcheckwake, stampmemo, gotestparse, rollup, scaffold,
// opencore, coverage, transport, interactionpolicy, testpackageconcurrency,
// ontology, observability, demo, brand) and this regression guard itself.
func TestAuditFifteenUtilityPlatformZeroQAAST(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	packageDirs := []string{
		"pkg/evolution",
		"pkg/systemcheckwake",
		"pkg/stampmemo",
		"pkg/gotestparse",
		"pkg/rollup",
		"pkg/scaffold",
		"pkg/opencore",
		"pkg/coverage",
		"pkg/transport",
		"pkg/interactionpolicy",
		"pkg/testpackageconcurrency",
		"pkg/ontology",
		"pkg/observability",
		"pkg/demo",
		"pkg/brand",
	}

	var targets []string
	for _, pkgDir := range packageDirs {
		absDir := filepath.Join("..", "..", "..", pkgDir)
		entries, err := fileutil.ReadDir(absDir)
		if err != nil {
			t.Fatalf("ReadDir(%s) failed: %v", pkgDir, err)
		}
		goFileCount := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			targets = append(targets, filepath.Join(pkgDir, entry.Name()))
			goFileCount++
		}
		if goFileCount == 0 {
			t.Fatalf("expected at least one .go file in %s", pkgDir)
		}
	}
	targets = append(targets, "pkg/validation/qa/fifteen_utility_platform_zero_qa_ast_regression_test.go")

	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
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

// TestAuditFifteenUtilityPlatformZeroQAAST_NegativeBoundary ensures the
// ASTAuditor guard fails closed when presented with synthetic error_handling_debt
// and abstraction_violation defects, proving the regression test cannot pass vacuously.
func TestAuditFifteenUtilityPlatformZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func probeWork() error { return nil }",
		"",
		"func badPatterns(v int) int {",
		"\t_ = probeWork()",
		"\tif v == 1 {",
		"\t\treturn 10",
		"\t} else if v == 2 {",
		"\t\treturn 20",
		"\t} else if v == 3 {",
		"\t\treturn 30",
		"\t}",
		"\treturn 0",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_fifteen_utility_platform_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}

	foundErrDebt := false
	foundAbstraction := false
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		switch v.Type {
		case "error_handling_debt":
			foundErrDebt = true
		case "abstraction_violation":
			foundAbstraction = true
		}
	}
	if !foundErrDebt {
		t.Fatalf("expected ASTAuditor to flag synthetic error_handling_debt, got violations=%v", violations)
	}
	if !foundAbstraction {
		t.Fatalf("expected ASTAuditor to flag synthetic abstraction_violation, got violations=%v", violations)
	}
}
