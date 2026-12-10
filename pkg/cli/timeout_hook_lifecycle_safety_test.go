package cli

import (
	"testing"
	"time"
)

func TestTimeoutHookLifecycle_NilAndNegativeGuards(t *testing.T) {
	var nilHook *TimeoutHook
	nilHook.SetEnabled(false)
	nilHook.SetMaxTimeout(time.Minute)
	nilHook.SetCommandTimeout("object list", time.Minute)
	nilHook.SetMetricsStore(nil)
	nilHook.Wait()
	if nilHook.getMetricsStore() != nil {
		t.Fatal("nil getMetricsStore should return nil")
	}
	if nilHook.getTimeoutConfig() == nil {
		t.Fatal("nil getTimeoutConfig should fall back to globalTimeoutConfig")
	}

	h := NewTimeoutHook()
	origMax := h.maxTimeout
	h.SetMaxTimeout(-5 * time.Second)
	if h.maxTimeout != origMax {
		t.Fatalf("negative SetMaxTimeout mutated maxTimeout to %v", h.maxTimeout)
	}
	h.SetCommandTimeout("object list", -1*time.Second)
	if _, exists := h.commandTimeouts["object list"]; exists {
		t.Fatal("negative SetCommandTimeout should be ignored")
	}

	if isAllUpperOrDigit("") || isHexString("") {
		t.Fatal("empty string should not match isAllUpperOrDigit or isHexString")
	}
}
