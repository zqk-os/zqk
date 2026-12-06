package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestAllocator_NoPartOfAliasingNegativeTokensAndNilGuard(t *testing.T) {
	var nilAlloc *Allocator
	if got := nilAlloc.Allocate([]ContextNode{{ID: "a"}}); got != nil {
		t.Fatalf("expected nil from nil Allocator, got %v", got)
	}

	// Backing array with spare capacity: append(PartOf, DependsOn...) would overwrite backing[1] without cloning.
	backing := []string{"parent", "SENTINEL"}
	partOf := backing[:1]

	alloc := NewAllocator(10)
	got := alloc.Allocate([]ContextNode{
		{ID: "parent", Tokens: 5, Weight: 1},
		{ID: "dep", Tokens: 5, Weight: 1},
		{ID: "core", Tokens: -100, Weight: 10, IsCore: true, PartOf: partOf, DependsOn: []string{"dep"}},
		{ID: "overflow", Tokens: 11, Weight: 1},
	})

	if backing[1] != "SENTINEL" {
		t.Fatalf("Allocator corrupted caller PartOf backing array: backing[1]=%q", backing[1])
	}
	for _, n := range got {
		if n.ID == "overflow" {
			t.Fatal("negative Tokens must not inflate budget to admit overflow node")
		}
	}
}

type noopIdleDetector struct{}

func (noopIdleDetector) IsIdle(context.Context, string) (bool, error) { return false, nil }
func (noopIdleDetector) MarkActive(context.Context, string) error     { return nil }

type noopChatResponder struct{}

func (noopChatResponder) Engage(context.Context, string, string) error { return nil }

func TestIdlePreventionMiddleware_Sub2nsThresholdRaceAndNilGuards(t *testing.T) {
	nilNext := IdlePreventionMiddleware("agent-1", IdlePreventionOptions{
		Detector:  noopIdleDetector{},
		Responder: noopChatResponder{},
	}, nil)
	if _, err := nilNext(&Context{Ctx: context.Background()}, nil); err == nil {
		t.Fatal("expected error for nil next stage")
	}

	// IdleThreshold=1ns previously divided to 0 and panicked time.NewTicker(0).
	mw := IdlePreventionMiddleware("agent-1", IdlePreventionOptions{
		Detector:      noopIdleDetector{},
		Responder:     noopChatResponder{},
		IdleThreshold: 1 * time.Nanosecond,
	}, func(_ *Context, payload any) (any, error) {
		return payload, nil
	})

	// Concurrent invocations must not race on captured opts.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("pkg/pipeline", "idle_mw_race_test").StartSimple(func() {
			defer wg.Done()
			if _, err := mw(nil, "ok"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
}

func TestOrchestrator_NilAndCancelledGuards(t *testing.T) {
	var nilOrch *Orchestrator
	nilOrch.RegisterPlugin(nil)
	if err := nilOrch.Advance(context.Background(), nil, "exec-1"); err == nil {
		t.Fatal("expected error from nil Orchestrator.Advance")
	}

	orch := NewOrchestrator(nil)
	orch.RegisterPlugin(nil)
	if err := orch.Advance(context.Background(), nil, "exec-1"); err == nil {
		t.Fatal("expected error for nil store in Orchestrator.Advance")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := orch.Advance(cancelCtx, nil, "exec-1"); err == nil {
		t.Fatal("expected error for cancelled ctx in Orchestrator.Advance")
	}
}
