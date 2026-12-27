package scheduler

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

// notifDecomRunner records banner commands instead of executing them.
type notifDecomRunner struct {
	mu   sync.Mutex
	cmds [][]string
	err  error
}

func (r *notifDecomRunner) run(cmd *exec.Cmd) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cmds = append(r.cmds, append([]string(nil), cmd.Args...))
	return []byte("runner output"), r.err
}

func (r *notifDecomRunner) calls() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.cmds...)
}

// swapDesktopNotifyHooks installs run (and disabled, when non-nil) for one test.
func swapDesktopNotifyHooks(t *testing.T, disabled func() bool, run func(*exec.Cmd) ([]byte, error)) {
	t.Helper()
	desktopNotifyHooks.mu.Lock()
	prevDisabled, prevRun := desktopNotifyHooks.disabled, desktopNotifyHooks.run
	if disabled != nil {
		desktopNotifyHooks.disabled = disabled
	}
	desktopNotifyHooks.run = run
	desktopNotifyHooks.mu.Unlock()
	t.Cleanup(func() {
		desktopNotifyHooks.mu.Lock()
		desktopNotifyHooks.disabled, desktopNotifyHooks.run = prevDisabled, prevRun
		desktopNotifyHooks.mu.Unlock()
	})
}

func notifDecomLogger() logging.Logger {
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func notifDecomFailure(priority NotificationPriority) *JobNotification {
	return CreateJobNotification("SCH-notif-decom", JobTypeRunWrapper, "testing", notificationEventFailed, priority, time.Second, errors.New("exit status 1"), nil)
}

func notifDecomCriticalNotice() EscalationNotice {
	return EscalationNotice{Severity: EscalationSeverityCritical, Title: "notif-decom", Issues: []string{"notif-decom escalation"}}
}

func notifDecomBannerBinary(goos string) string {
	return map[string]string{"darwin": "osascript", "linux": "notify-send", "windows": "powershell"}[goos]
}

func TestNotifDecom_GoTestNeverExecutesDesktopBanner(t *testing.T) {
	r := &notifDecomRunner{}
	swapDesktopNotifyHooks(t, nil, r.run)

	nd := NewNotificationDisplayForRoot(notifDecomLogger(), t.TempDir())
	nd.Display(notifDecomFailure(PriorityCritical))
	nd.DisplayDesktopNotification(notifDecomFailure(PriorityHigh))
	if err := (&MacOSNotificationProvider{ProjectRoot: t.TempDir()}).Escalate(context.Background(), notifDecomCriticalNotice()); err != nil {
		t.Fatalf("Escalate under go test: %v", err)
	}
	if calls := r.calls(); len(calls) != 0 {
		t.Fatalf("go test executed desktop banner commands: %v", calls)
	}
}

func TestNotifDecom_DaemonStillExecutesDesktopBanner(t *testing.T) {
	r := &notifDecomRunner{}
	swapDesktopNotifyHooks(t, func() bool { return false }, r.run)

	nd := NewNotificationDisplayForRoot(notifDecomLogger(), t.TempDir())
	nd.DisplayDesktopNotification(notifDecomFailure(PriorityLow))
	nd.DisplayDesktopNotification(notifDecomFailure(PriorityHigh))

	calls := r.calls()
	want := notifDecomBannerBinary(runtime.GOOS)
	if want == "" {
		if len(calls) != 0 {
			t.Fatalf("unsupported platform ran %v", calls)
		}
		return
	}
	if len(calls) != 1 || calls[0][0] != want {
		t.Fatalf("daemon banner calls = %v, want one %s (low priority skipped)", calls, want)
	}
	if joined := strings.Join(calls[0], " "); !strings.Contains(joined, "SCH-notif-decom") || !strings.Contains(joined, "exit status 1") {
		t.Fatalf("banner text missing job id or real error: %q", joined)
	}
}

func TestNotifDecom_DaemonBannerFailureIsBestEffort(t *testing.T) {
	r := &notifDecomRunner{err: errors.New("osascript unavailable")}
	swapDesktopNotifyHooks(t, func() bool { return false }, r.run)

	NewNotificationDisplay(notifDecomLogger()).DisplayDesktopNotification(notifDecomFailure(PriorityCritical))
	err := (&MacOSNotificationProvider{}).Escalate(context.Background(), notifDecomCriticalNotice())

	if runtime.GOOS != "darwin" {
		if err != nil {
			t.Fatalf("non-darwin Escalate must be a no-op, got %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), "macos notification failed: runner output") {
		t.Fatalf("Escalate error = %v, want wrapped runner failure", err)
	}
	calls := r.calls()
	if len(calls) != 2 || calls[1][0] != "osascript" || !strings.Contains(strings.Join(calls[1], " "), macOSCriticalEscalationTitle) {
		t.Fatalf("escalation banner calls = %v", calls)
	}
}

func TestNotifDecom_DesktopNotificationCommandPerPlatform(t *testing.T) {
	darwin := desktopNotificationCommand("darwin", `say "hi"`, `back\slash`, PriorityHigh)
	if darwin.Args[0] != "osascript" || !strings.Contains(darwin.Args[2], `with title "say \"hi\""`) || !strings.Contains(darwin.Args[2], `back\\slash`) {
		t.Fatalf("darwin command = %v", darwin.Args)
	}
	for priority, urgency := range map[NotificationPriority]string{PriorityCritical: "critical", PriorityHigh: "normal"} {
		linux := desktopNotificationCommand("linux", "T", "B", priority)
		if strings.Join(linux.Args, " ") != "notify-send -u "+urgency+" T B" {
			t.Fatalf("linux %s command = %v", priority, linux.Args)
		}
	}
	windows := desktopNotificationCommand("windows", "<T>", "a&b", PriorityHigh)
	if windows.Args[0] != "powershell" || !strings.Contains(windows.Args[2], "&lt;T&gt;") || !strings.Contains(windows.Args[2], "a&amp;b") {
		t.Fatalf("windows command = %v", windows.Args)
	}
	if cmd := desktopNotificationCommand("plan9", "T", "B", PriorityHigh); cmd != nil {
		t.Fatalf("unsupported platform built %v", cmd.Args)
	}
}

func TestNotifDecom_UnsupportedPlatformExecutesNothing(t *testing.T) {
	r := &notifDecomRunner{}
	swapDesktopNotifyHooks(t, func() bool { return false }, r.run)
	out, err := runDesktopNotificationCommand(func() *exec.Cmd {
		return desktopNotificationCommand("plan9", "T", "B", PriorityHigh)
	})
	if out != nil || err != nil || len(r.calls()) != 0 {
		t.Fatalf("unsupported platform: out=%q err=%v calls=%v", out, err, r.calls())
	}
}
