package audit

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

type noopPolicy struct{}

func (noopPolicy) Name() string                                      { return "noop" }
func (noopPolicy) Evaluate(ctx context.Context, _ AuditRecord) error { return nil }

func TestPolicyEngineConcurrencyAndNilGuards(t *testing.T) {
	var nilViolation *PolicyViolationError
	if got := nilViolation.Error(); got == "" {
		t.Fatalf("expected non-empty error string for nil PolicyViolationError")
	}

	var nilEngine *PolicyEngine
	nilEngine.RegisterPolicy(noopPolicy{})
	if err := nilEngine.Validate(context.Background(), AuditRecord{ID: "r1"}); err != nil {
		t.Fatalf("nil Validate error: %v", err)
	}

	engine := NewPolicyEngine()
	engine.RegisterPolicy(nil)
	if err := engine.Validate(nilContext, AuditRecord{ID: "r2"}); err != nil {
		t.Fatalf("Validate with nil policy and nil ctx error: %v", err)
	}

	// Concurrent RegisterPolicy + Validate must be race-free.
	var wg sync.WaitGroup
	for range 4 {
		goroutinelabels.NewGoroutine("test_policy_register", "concurrent policy registration").
			WithWaitGroup(&wg).
			StartSimple(func() {
				engine.RegisterPolicy(noopPolicy{})
			})
		goroutinelabels.NewGoroutine("test_policy_validate", "concurrent policy validation").
			WithWaitGroup(&wg).
			StartSimple(func() {
				if err := engine.Validate(context.Background(), AuditRecord{ID: "r3"}); err != nil {
					t.Errorf("concurrent Validate failed: %v", err)
				}
			})
	}
	wg.Wait()
}
