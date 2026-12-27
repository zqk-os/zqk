package agentfeed

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// UnrepairedWakeReason classifies why a peer wake did not succeed after feed append.
type UnrepairedWakeReason string

const (
	UnrepairedWakeFailed       UnrepairedWakeReason = "wake_failed"
	UnrepairedWakeSkipped      UnrepairedWakeReason = "wake_skipped"
	UnrepairedWakeStampNotLive UnrepairedWakeReason = "stamp_not_live" // TPM stamp / no live subscriber
)

// desktopNotifyFn is overridden in tests. Best-effort OS banner; never blocks feed success.
var desktopNotifyFn = defaultDesktopNotify

var desktopNotifyMu sync.Mutex

// AlertUnrepairedWake records that feed append succeeded but peer wake did not.
// Best-effort Darwin/Linux desktop notify + returns a stable reason string for CLI output.
//
// session last_activity lease lives in pkg/mcp (TouchSessionLastActivity).
func AlertUnrepairedWake(eventID, detail string, reason UnrepairedWakeReason) string {
	return AlertUnrepairedWakeForProject(zqkenv.ProjectRoot().Get(), eventID, detail, reason)
}

// AlertUnrepairedWakeForProject records an unrepaired wake and names the kernel
// that emitted the desktop notification.
func AlertUnrepairedWakeForProject(projectRoot, eventID, detail string, reason UnrepairedWakeReason) string {
	detail = strings.TrimSpace(detail)
	eventID = strings.TrimSpace(eventID)
	title := "ZQK peer wake unrepaired"
	body := fmt.Sprintf("%s event=%s", reason, eventID)
	if detail != "" {
		body = body + " — " + truncateRunes(detail, 180)
	}
	title, body = hostservice.QualifyNotificationText(projectRoot, title, body)
	desktopNotifyMu.Lock()
	fn := desktopNotifyFn
	desktopNotifyMu.Unlock()
	if err := fn(title, body); err != nil {
		logging.LogSwallowedError(err)
	}
	return string(reason)
}

// IsUnrepairedWake reports whether a wake result should fail-loud to the human.
func IsUnrepairedWake(wake PeerWakeResult) (bool, UnrepairedWakeReason, string) {
	if !wake.Attempted {
		if sk := strings.TrimSpace(wake.Skipped); sk != "" {
			return true, UnrepairedWakeSkipped, sk
		}
		return false, "", ""
	}
	if err := strings.TrimSpace(wake.Error); err != "" {
		return true, UnrepairedWakeFailed, err
	}
	// Stamp-only TPM membrane must not look like a successful live wake.
	if !wake.Live {
		detail := strings.TrimSpace(wake.Transport)
		if detail == "" {
			detail = "non_live_transport"
		}
		return true, UnrepairedWakeStampNotLive, detail
	}
	return false, "", ""
}

// desktopNotifyDisabledFn and desktopNotifyRunFn let tests prove go test never
// executes the banner command while a daemon process still does.
var (
	desktopNotifyDisabledFn = hostservice.DesktopNotificationsDisabled
	desktopNotifyRunFn      = (*exec.Cmd).Run
)

func defaultDesktopNotify(title, body string) error {
	desktopNotifyMu.Lock()
	disabled, run := desktopNotifyDisabledFn, desktopNotifyRunFn
	desktopNotifyMu.Unlock()
	if disabled() {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf(`display notification %q with title %q`, body, title)
		return run(execwrap.Command("osascript", "-e", script))
	case "linux":
		return run(execwrap.Command("notify-send", "-u", "critical", title, body))
	default:
		return nil
	}
}

func truncateRunes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return strutil.CutUTF8Bytes(s, max) + "…"
}
