package agentfeed

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// swapUnrepairedWakeBannerHooks records banner commands for one test; disabled
// replaces the go test guard when non-nil.
func swapUnrepairedWakeBannerHooks(t *testing.T, disabled func() bool) *[][]string {
	t.Helper()
	var calls [][]string
	desktopNotifyMu.Lock()
	prevFn, prevDisabled, prevRun := desktopNotifyFn, desktopNotifyDisabledFn, desktopNotifyRunFn
	desktopNotifyFn = defaultDesktopNotify
	if disabled != nil {
		desktopNotifyDisabledFn = disabled
	}
	desktopNotifyRunFn = func(cmd *exec.Cmd) error {
		calls = append(calls, append([]string(nil), cmd.Args...))
		return nil
	}
	desktopNotifyMu.Unlock()
	t.Cleanup(func() {
		desktopNotifyMu.Lock()
		desktopNotifyFn, desktopNotifyDisabledFn, desktopNotifyRunFn = prevFn, prevDisabled, prevRun
		desktopNotifyMu.Unlock()
	})
	return &calls
}

func TestNotifDecom_UnrepairedWakeBannerSuppressedUnderGoTest(t *testing.T) {
	calls := swapUnrepairedWakeBannerHooks(t, nil)
	if got := AlertUnrepairedWakeForProject(t.TempDir(), "AFE-notif-decom", "peer offline", UnrepairedWakeFailed); got != string(UnrepairedWakeFailed) {
		t.Fatalf("reason = %q", got)
	}
	if len(*calls) != 0 {
		t.Fatalf("go test executed unrepaired-wake banner: %v", *calls)
	}
}

func TestNotifDecom_UnrepairedWakeBannerStillRunsForDaemon(t *testing.T) {
	calls := swapUnrepairedWakeBannerHooks(t, func() bool { return false })
	AlertUnrepairedWakeForProject(t.TempDir(), "AFE-notif-decom", "peer offline", UnrepairedWakeSkipped)

	want := map[string]string{"darwin": "osascript", "linux": "notify-send"}[runtime.GOOS]
	if want == "" {
		if len(*calls) != 0 {
			t.Fatalf("unsupported platform ran %v", *calls)
		}
		return
	}
	if len(*calls) != 1 || (*calls)[0][0] != want || !strings.Contains(strings.Join((*calls)[0], " "), "AFE-notif-decom") {
		t.Fatalf("daemon banner calls = %v, want one %s naming the event", *calls, want)
	}
}
