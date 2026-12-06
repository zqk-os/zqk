package cli

import (
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestParseTimeoutValueOverflowAndBounds(t *testing.T) {
	if d, ok := parseTimeoutValue("9223372037"); ok || d != 0 {
		t.Fatalf("parseTimeoutValue(overflow seconds) = (%v, %v), want (0, false)", d, ok)
	}
	if d, ok := parseTimeoutValue("180"); !ok || d != 180*time.Second {
		t.Fatalf("parseTimeoutValue(180) = (%v, %v), want (180s, true)", d, ok)
	}
	if d, ok := parseTimeoutValue("0"); !ok || d != 0 {
		t.Fatalf("parseTimeoutValue(0) = (%v, %v), want (0, true)", d, ok)
	}
}

func TestTimeoutHookNilReceiverSafety(t *testing.T) {
	var nilHook *TimeoutHook
	nilHook.SetEnabled(false)
	nilHook.SetMaxTimeout(time.Second)
	nilHook.SetCommandTimeout("x", time.Second)
	nilHook.SetMetricsStore(nil)
	nilHook.Wait()
	if nilHook.getMetricsStore() != nil {
		t.Fatalf("expected nil metrics store")
	}
	_ = nilHook.getTimeoutConfig()
}

func TestHandleDryRunNilCmdAndNilLoggerSafety(t *testing.T) {
	if handled, res, err := HandleDryRun(nil, map[string]any{"a": 1}, "goal", nil, "goal"); handled || res != nil || err != nil {
		t.Fatalf("HandleDryRun(nil cmd) = (%v, %v, %v), want (false, nil, nil)", handled, res, err)
	}
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("dry-run", true, "")
	handled, res, err := HandleDryRun(cmd, map[string]any{"a": 1}, "goal", nil, "goal")
	if err != nil || !handled || res == nil {
		t.Fatalf("HandleDryRun(nil logger) = (%v, %v, %v), want (true, non-nil, nil)", handled, res, err)
	}
}
