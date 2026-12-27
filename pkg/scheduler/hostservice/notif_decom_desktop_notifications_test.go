package hostservice

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestNotifDecom_DesktopNotificationsDisabled(t *testing.T) {
	envName := zqkenv.DisableDesktopNotifications().Name()
	if envName != "ZQK_DISABLE_DESKTOP_NOTIFICATIONS" {
		t.Fatalf("env name = %q", envName)
	}
	t.Setenv(envName, "")
	if !DesktopNotificationsDisabled() {
		t.Fatal("go test binary must suppress desktop notifications")
	}

	origTesting := isTestingProcess
	t.Cleanup(func() { isTestingProcess = origTesting })
	isTestingProcess = func() bool { return false }

	for value, want := range map[string]bool{"": false, "  ": false, "1": true, "true": true} {
		t.Setenv(envName, value)
		if got := DesktopNotificationsDisabled(); got != want {
			t.Fatalf("daemon with %s=%q: disabled=%v want %v", envName, value, got, want)
		}
	}
}
