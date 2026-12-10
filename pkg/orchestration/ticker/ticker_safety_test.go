package ticker

import (
	"context"
	"testing"
)

func TestActivityTicker_NilZeroValueAndNonPositiveIntervalGuards(t *testing.T) {
	t.Parallel()

	var nilTicker *ActivityTicker
	nilTicker.Tick("p", "w")
	if got := nilTicker.GetStatus(); got != nil {
		t.Fatalf("expected nil status for nil ticker, got %v", got)
	}
	nilTicker.Display(0)
	nilTicker.RunHeartbeat(context.Background(), 0)

	var zero ActivityTicker
	zero.Tick("z-persona", "ws-z")
	zero.Tick("a-persona", "ws-a")
	status := zero.GetStatus()
	if len(status) != 2 || status[0].Persona != "a-persona" || status[1].Persona != "z-persona" {
		t.Fatalf("expected sorted status [a-persona, z-persona], got %+v", status)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Non-positive interval must not panic in time.NewTicker.
	zero.RunHeartbeat(ctx, 0)
	zero.RunHeartbeat(ctx, -5)
}
