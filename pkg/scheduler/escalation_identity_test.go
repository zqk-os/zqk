package scheduler

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
)

func TestMacOSEscalationText_IncludesKernelIdentity(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "container-tools-rs")
	title, body := macOSEscalationText(root, EscalationNotice{
		Title:    "CAP review failed",
		Severity: EscalationSeverityCritical,
		Issues:   []string{"system check failed"},
	})
	label := hostservice.InstanceLabel(root)
	if !strings.Contains(title, label) || !strings.Contains(title, "ZQK Critical Escalation") {
		t.Fatalf("title %q missing kernel identity", title)
	}
	if !strings.Contains(body, label) || !strings.Contains(body, "system check failed") {
		t.Fatalf("body %q missing kernel identity", body)
	}
}
