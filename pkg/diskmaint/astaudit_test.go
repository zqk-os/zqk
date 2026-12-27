package diskmaint

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// diskMaintenanceSources are the files that implement disk maintenance outside
// this package.
var diskMaintenanceSources = []string{
	"../../cmd/zqk/system/disk_maintenance.go",
	"../../cmd/zqk/system/disk_maintenance_test.go",
	"../../cmd/zqk/system/disk_maintenance_cmd_test.go",
	"../../cmd/zqk/system/init_scaffold_guards_test.go",
	"../../cmd/zqk/system/link_worktree.go",
	"../../pkg/cli/bldr_cli_cmd_v1/system_disk_maintenance_command_builder_test.go",
	"../../pkg/scheduler/handlers_disk_maintenance.go",
	"../../pkg/scheduler/handlers_disk_maintenance_test.go",
	"../../pkg/scheduler/handlers_idle_cleanup.go",
}

func TestDiskMaintenanceSources_ASTAuditorClean(t *testing.T) {
	own, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	auditor := qa.NewASTAuditor()
	for _, file := range append(own, diskMaintenanceSources...) {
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
