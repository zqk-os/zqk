package hostservice_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
)

func TestInstanceLabel_IncludesDirectoryAndRootID(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "container-tools-rs")
	label := hostservice.InstanceLabel(root)
	wantID := hostservice.RootID(root)
	if !strings.Contains(label, "container-tools-rs") {
		t.Fatalf("label %q missing project directory", label)
	}
	if !strings.Contains(label, wantID) {
		t.Fatalf("label %q missing root_id %q", label, wantID)
	}
}

func TestInstanceLabel_DistinguishesRoots(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	a := hostservice.InstanceLabel(filepath.Join(base, "zqk-public-candidate"))
	b := hostservice.InstanceLabel(filepath.Join(base, "container-tools-rs"))
	if a == "" || b == "" || a == b {
		t.Fatalf("labels must differ across kernels: %q vs %q", a, b)
	}
}

func TestQualifyNotificationText_PrefixesKernelIdentity(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "zqk-scientist")
	title, body := hostservice.QualifyNotificationText(root, "Job Failed", "Job SCH-cleanup failed")
	label := hostservice.InstanceLabel(root)
	if !strings.Contains(title, label) || !strings.Contains(title, "Job Failed") {
		t.Fatalf("title %q missing identity or original title", title)
	}
	if !strings.Contains(body, label) || !strings.Contains(body, "Job SCH-cleanup failed") {
		t.Fatalf("body %q missing identity or original body", body)
	}
}

func TestQualifyNotificationText_EmptyRootLeavesTextUnchanged(t *testing.T) {
	t.Parallel()
	title, body := hostservice.QualifyNotificationText("", "Job Failed", "boom")
	if title != "Job Failed" || body != "boom" {
		t.Fatalf("empty root changed text: title=%q body=%q", title, body)
	}
}
