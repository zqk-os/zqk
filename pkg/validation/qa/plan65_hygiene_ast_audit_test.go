package qa

import (
	"path/filepath"
	"testing"
)

func TestAuditPlan65HygieneTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/releasegate/goreleaser_cosign_test.go",
		"pkg/objectidcache/cache_race_regression_test.go",
		"cmd/zqk/feed/remote_mtls_3167_test.go",
		"cmd/zqk/feed/watch.go",
		"cmd/zqk/feed/mcp_daemon.go",
		"cmd/zqk/feed/wake.go",
		"pkg/mcp/client_tls.go",
		"pkg/mcp/client_tls_test.go",
		"pkg/mcp/proxy.go",
		"pkg/mcp/server_handlers_events.go",
		"pkg/zqkenv/vars.go",
	}
	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if v.Severity == "error" || v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}
