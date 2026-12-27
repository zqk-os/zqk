package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestAgentLaunchSources_ASTAuditorClean(t *testing.T) {
	t.Parallel()
	files := []string{
		"launch.go",
		"launch_discovery.go",
		"launch_seat.go",
		"launch_resume.go",
		"launch_hooks.go",
		"launch_run.go",
		"launch_discovery_test.go",
		"launch_seat_test.go",
		"launch_render_test.go",
		"launch_run_test.go",
		"launch_hooks_errors_test.go",
		filepath.Join("..", "..", "..", "pkg", "ossharness", "provider.go"),
		filepath.Join("..", "..", "..", "pkg", "ossharness", "discovery.go"),
		filepath.Join("..", "..", "..", "pkg", "ossharness", "profile.go"),
		filepath.Join("..", "..", "..", "pkg", "ossharness", "resume.go"),
		filepath.Join("..", "..", "..", "pkg", "ossharness", "profile_errors_test.go"),
		filepath.Join("..", "..", "..", "pkg", "ossharness", "ossharnesstest", "fake_endpoint.go"),
	}
	auditor := qa.NewASTAuditor()
	for _, file := range files {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
