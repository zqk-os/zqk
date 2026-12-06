package audit

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type noopPolicy struct{}

func (noopPolicy) Name() string                                { return "noop" }
func (noopPolicy) Evaluate(context.Context, AuditRecord) error { return nil }

func TestPolicyEngine_NilGuardsAndConcurrentSafety(t *testing.T) {
	t.Parallel()

	var nilEngine *PolicyEngine
	nilEngine.RegisterPolicy(noopPolicy{})
	if err := nilEngine.Validate(nil, AuditRecord{ID: "x"}); err != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("expected nil PolicyEngine.Validate to return nil, got %v", err)
	}

	engine := NewPolicyEngine()
	engine.RegisterPolicy(nil)
	if err := engine.Validate(nil, AuditRecord{ID: "x"}); err != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("expected nil policy to be ignored and nil ctx handled, got %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.StartNamedGoroutine("audit-policy-test", "concurrent-validate", func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				engine.RegisterPolicy(noopPolicy{})
				if err := engine.Validate(context.Background(), AuditRecord{ID: "r"}); err != nil {
					t.Errorf("unexpected validate error: %v", err)
				}
			}
		})
	}
	wg.Wait()
}
