package system

import (
	"testing"
	"time"
)

func TestDefaultSystemStatusCheckTimeout_AccommodatesLargeKernels(t *testing.T) {
	t.Parallel()
	if defaultSystemStatusCheckTimeout < 30*time.Second {
		t.Fatalf("defaultSystemStatusCheckTimeout = %v, want >= 30s so 5,000+ object kernels do not falsely time out", defaultSystemStatusCheckTimeout)
	}
}
