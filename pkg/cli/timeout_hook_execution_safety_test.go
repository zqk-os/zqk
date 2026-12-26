package cli

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestTimeoutHookExecution_NilAndLoggerGuards(t *testing.T) {
	var nilHook *TimeoutHook
	called := false
	if err := nilHook.WrapCommandWithContext(nilContext, "object list", nil, nil, func(execCtx context.Context) error {
		called = true
		if execCtx == nil {
			t.Error("expected non-nil execCtx even when caller passed nil ctx")
		}
		return nil
	}); err != nil {
		t.Fatalf("nil hook returned error: %v", err)
	}
	if !called {
		t.Fatal("expected fn to run when hook is nil")
	}

	h := &TimeoutHook{enabled: true, maxTimeout: time.Minute, logger: nil}
	if err := h.WrapCommandWithContext(nilContext, "object list", nil, nil, nil); err != nil {
		t.Fatalf("nil fn returned error: %v", err)
	}
	if err := h.WrapCommandWithContext(nilContext, "object list", []string{"--timeout", "5s"}, nil, func(execCtx context.Context) error {
		if execCtx == nil {
			t.Error("expected non-nil execCtx")
		}
		return nil
	}); err != nil {
		t.Fatalf("nil ctx + nil logger returned error: %v", err)
	}
}

func TestTimeoutHookExecution_ConcurrentSetEnabledRaceFree(t *testing.T) {
	h := &TimeoutHook{enabled: true, maxTimeout: time.Minute, logger: nil}
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("test", "enabled-writer").StartSimple(func() {
		defer wg.Done()
		for i := range 40 {
			h.SetEnabled(i%2 == 0)
		}
	})
	goroutinelabels.NewGoroutine("test", "enabled-reader").StartSimple(func() {
		defer wg.Done()
		for range 40 {
			_ = h.WrapCommandWithContext(context.Background(), "object list", []string{"--timeout", "0"}, nil, func(context.Context) error {
				return nil
			})
		}
	})
	wg.Wait()
	h.Wait()
}

func TestTimeoutHookExecution_BuildCommandMetricClonesContextMaps(t *testing.T) {
	h := &TimeoutHook{enabled: true, logger: nil}
	cmdCtx := &CommandContext{
		ActorRoles: []string{"tpm"},
		Flags:      map[string]any{"format": "json"},
	}
	metric := h.buildCommandMetric("object list", "object list", nil, cmdCtx, time.Now(), time.Now(), nil, false, 0)

	// Mutate caller's map and slice after building metric
	cmdCtx.Flags["format"] = "mutated"
	cmdCtx.ActorRoles[0] = "mutated"

	if metric.Flags["format"] != "json" {
		t.Fatalf("metric.Flags was mutated by caller: got %v, want json", metric.Flags["format"])
	}
	if len(metric.ActorRoles) != 1 || metric.ActorRoles[0] != "tpm" {
		t.Fatalf("metric.ActorRoles was mutated by caller: got %v, want [tpm]", metric.ActorRoles)
	}
}
