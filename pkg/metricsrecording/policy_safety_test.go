package metricsrecording

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCollectAndReset_NilCollectCallback(t *testing.T) {
	EnterAllowRecording()
	defer LeaveAllowRecording()

	resetCalled := false
	id, err := CollectAndReset(nil, func() { resetCalled = true })
	if err != nil {
		t.Fatalf("expected nil error for nil collect callback, got %v", err)
	}
	if id != "" {
		t.Fatalf("expected empty metric ID, got %q", id)
	}
	if resetCalled {
		t.Fatalf("reset should not be called when collect is nil")
	}
}

func TestIsTruthy_TrimsWhitespace(t *testing.T) {
	t.Setenv(zqkenv.TestMetricsRecording().Name(), "  TRUE  ")
	if !Enabled() {
		t.Fatalf("expected whitespace-padded TRUE to enable metrics recording")
	}
	t.Setenv(zqkenv.TestMetricsRecording().Name(), " 1 ")
	if !Enabled() {
		t.Fatalf("expected whitespace-padded 1 to enable metrics recording")
	}
}
