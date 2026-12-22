package cli

import (
	"context"
	"testing"
	"time"
)

func TestWrapCommandWithResettableTimeout_NilGuardsAndResetWithNilLogger(t *testing.T) {
	var nilHook *TimeoutHook
	if err := nilHook.wrapCommandWithResettableTimeout(context.Background(), "mcp serve", "mcp serve", nil, nil, func() error { return nil }, time.Now(), time.Second); err == nil {
		t.Fatal("expected error for nil TimeoutHook")
	}

	h := &TimeoutHook{maxTimeout: time.Second, logger: nil}
	if err := h.wrapCommandWithResettableTimeout(context.Background(), "mcp serve", "mcp serve", nil, nil, nil, time.Now(), time.Second); err == nil {
		t.Fatal("expected error for nil fn")
	}

	// Nil ctx + nil logger + timeout reset + graceful timeout expiry must all succeed without panic.
	err := h.wrapCommandWithResettableTimeout(
		nilContext,
		"mcp serve",
		"mcp serve",
		nil,
		nil,
		func() error {
			ResetTimeout()
			<-GetServerContext().Done()
			return nil
		},
		time.Now(),
		40*time.Millisecond,
	)
	if err != nil {
		t.Fatalf("expected graceful nil error on idle timeout, got %v", err)
	}
}
