package cleanup

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestASTAudit_AtomicPurgeAndScrub(t *testing.T) {
	t.Parallel()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Dir(file)
	auditor := qa.NewASTAuditor()
	for _, name := range []string{"atomic_purge.go", "scrub_sqlite.go"} {
		path := filepath.Join(dir, name)
		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", name, err)
		}
		for _, v := range violations {
			t.Logf("%s [%s] %s: %s", name, v.Severity, v.Pos, v.Message)
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("%s [%s] %s: %s", name, v.Severity, v.Pos, v.Message)
			}
		}
	}
}
