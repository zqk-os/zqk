package scheduler

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
)

func TestDesktopNotificationText_IncludesKernelIdentity(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "container-tools-rs")
	notif := CreateJobNotification("SCH-cleanup", "cleanup", "maintenance", notificationEventFailed, PriorityHigh, 0, errString("audit_event"), nil)
	title, body := desktopNotificationText(root, notif)
	label := hostservice.InstanceLabel(root)
	if !strings.Contains(title, label) {
		t.Fatalf("desktop title %q missing kernel label %q", title, label)
	}
	if !strings.Contains(body, label) {
		t.Fatalf("desktop body %q missing kernel label %q", body, label)
	}
	if !strings.Contains(title, "Job Failed") && !strings.Contains(body, "SCH-cleanup") {
		t.Fatalf("desktop text lost failure detail: title=%q body=%q", title, body)
	}
}

func TestDesktopNotificationText_DifferentKernelsStayDistinct(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	notif := CreateJobNotification("SCH-cleanup", "cleanup", "maintenance", notificationEventFailed, PriorityHigh, 0, errString("audit_event"), nil)
	titleA, bodyA := desktopNotificationText(filepath.Join(base, "zqk-public-candidate"), notif)
	titleB, bodyB := desktopNotificationText(filepath.Join(base, "container-tools-rs"), notif)
	if titleA == titleB || bodyA == bodyB {
		t.Fatalf("failure notifications collided across kernels: %q / %q", titleA, titleB)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
