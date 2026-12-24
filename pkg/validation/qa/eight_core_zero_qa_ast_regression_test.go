package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestEightCorePackagesZeroQAASTRegression verifies zero blocking ASTAuditor
// findings across every Go file in the eight core packages (kernelcas,
// healthcheck, lockhealth, diskusage, closureevidence, filter, functional,
// hostload) and this regression guard itself.
func TestEightCorePackagesZeroQAASTRegression(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	packageDirs := []string{
		"pkg/kernelcas",
		"pkg/healthcheck",
		"pkg/lockhealth",
		"pkg/diskusage",
		"pkg/closureevidence",
		"pkg/filter",
		"pkg/functional",
		"pkg/hostload",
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
	targets = append(targets, "pkg/validation/qa/eight_core_zero_qa_ast_regression_test.go")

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

// TestEightCorePackagesZeroQAASTRegression_NegativeBoundary ensures the
// ASTAuditor guard fails closed when presented with a synthetic swallowed-error
// violation, proving the regression test cannot pass vacuously.
func TestEightCorePackagesZeroQAASTRegression_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func probeLock() error { return nil }",
		"",
		"func badSwallow() {",
		"\t_ = probeLock()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_eight_core_negative_test.go", synthetic)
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
