package scheduler

import (
	"os/exec"
	"sync"

	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
)

// desktopNotifyHooks is the seam between scheduler banners and the host. Tests
// swap disabled/run to prove go test never executes a banner command while a
// daemon process still does.
var desktopNotifyHooks = struct {
	mu       sync.RWMutex
	disabled func() bool
	run      func(*exec.Cmd) ([]byte, error)
}{
	disabled: hostservice.DesktopNotificationsDisabled,
	run:      (*exec.Cmd).CombinedOutput,
}

// runDesktopNotificationCommand builds and executes an OS banner command unless
// banners are suppressed (go test, ZQK_DISABLE_DESKTOP_NOTIFICATIONS). A nil
// command from build means the platform has no banner support.
func runDesktopNotificationCommand(build func() *exec.Cmd) ([]byte, error) {
	desktopNotifyHooks.mu.RLock()
	disabled, run := desktopNotifyHooks.disabled, desktopNotifyHooks.run
	desktopNotifyHooks.mu.RUnlock()
	if disabled() {
		return nil, nil
	}
	cmd := build()
	if cmd == nil {
		return nil, nil
	}
	return run(cmd)
}
