package releasegate_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func isReleaseGateBlockingSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

func TestGoreleaserCosignTests_ZeroBlockingASTViolations(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	targets := []string{
		"goreleaser_cosign_test.go",
		"goreleaser_cosign_ast_audit_test.go",
	}
	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			if isReleaseGateBlockingSeverity(v.Severity) {
				t.Errorf("AST violation in %s [%s/%s] %s: %s", file, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func TestGoreleaserCosignASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func leakedGoroutine() {",
		"\tgo func() {}()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_releasegate_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isReleaseGateBlockingSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got %v", violations)
	}
}
