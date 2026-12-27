package hostservice

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// DesktopNotificationsDisabled reports whether OS desktop banners (osascript,
// notify-send, PowerShell toasts) must be suppressed: always inside a Go test
// binary, or when ZQK_DISABLE_DESKTOP_NOTIFICATIONS is set to a non-empty value.
func DesktopNotificationsDisabled() bool {
	if isTestingProcess() {
		return true
	}
	return strings.TrimSpace(zqkenv.DisableDesktopNotifications().Get()) != ""
}
