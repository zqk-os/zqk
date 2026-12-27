package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// The QA truth-sentinel withholds QASuccess on #3502 artifacts that carry blocking AST violations.
func TestGH3502Artifacts_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	agentpromptDir := filepath.Join("..", "..", "..", "pkg", "agentprompt")
	auditor := qa.NewASTAuditor()
	for _, file := range []string{
		"hook_subagent_start.go",
		"hook_subagent_context_3502_test.go",
		filepath.Join(agentpromptDir, "project_intent.go"),
		filepath.Join(agentpromptDir, "project_intent_test.go"),
	} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			switch strings.ToLower(v.Severity) {
			case "high", "medium", "error":
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
