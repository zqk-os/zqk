package cli

import (
	"testing"
	"time"
)

func TestTimeoutHookCalculation_ResourceHygieneBuiltinHeadroom(t *testing.T) {
	t.Parallel()

	normalized := "zqk system resource-hygiene"
	timeout, ok := builtinDefaultTimeout(normalized)
	if !ok {
		t.Fatalf("expected built-in timeout rule for %q", normalized)
	}
	if timeout < 60*time.Second {
		t.Fatalf("expected built-in timeout >= 60s for %q, got %v", normalized, timeout)
	}

	idle, ok := builtinDefaultIdleShutdown(normalized)
	if !ok {
		t.Fatalf("expected built-in idle_shutdown rule for %q", normalized)
	}
	if idle < 60*time.Second {
		t.Fatalf("expected built-in idle_shutdown >= 60s for %q, got %v", normalized, idle)
	}

	if !isBuiltinChildMaxTimeoutExempt(normalized) {
		t.Fatalf("expected %q to be child_max_timeout_exempt", normalized)
	}
}
