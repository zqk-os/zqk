package audit

import (
	"context"
	"fmt"
	"sync"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"

	"golang.org/x/sync/errgroup"
)

// Policy defines the interface for an audit policy.
type Policy interface {
	Name() string
	Evaluate(ctx context.Context, record AuditRecord) error
}

// PolicyViolationError is returned when a record violates a policy.
type PolicyViolationError struct {
	PolicyName string
	Reason     string
}

func (e *PolicyViolationError) Error() string {
	if e == nil {
		return "policy violated"
	}
	return fmt.Sprintf("policy %s violated: %s", e.PolicyName, e.Reason)
}

// PolicyEngine evaluates audit records against registered policies.
type PolicyEngine struct {
	mu       sync.RWMutex
	policies []Policy
}

// NewPolicyEngine creates a new PolicyEngine.
func NewPolicyEngine() *PolicyEngine {
	return &PolicyEngine{
		policies: make([]Policy, 0),
	}
}

// RegisterPolicy adds a policy to the engine.
func (e *PolicyEngine) RegisterPolicy(p Policy) {
	if e == nil || p == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.policies = append(e.policies, p)
}

// Validate checks a record against all registered policies.
// It returns a PolicyViolationError if any policy is violated.
func (e *PolicyEngine) Validate(ctx context.Context, record AuditRecord) error {
	if e == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	e.mu.RLock()
	policies := make([]Policy, len(e.policies))
	copy(policies, e.policies)
	e.mu.RUnlock()

	eg, gCtx := errgroup.WithContext(ctx)
	for _, p := range policies {
		if p == nil {
			continue
		}
		p := p // capture loop variable
		eg.Go(func() error {
			return p.Evaluate(gCtx, record)
		})
	}

	errChan := make(chan error, 1)
	goroutinelabels.StartNamedGoroutine("audit-policy-checker", "check audit policies asynchronously", func() {
		func() {
			errChan <- eg.Wait()
		}()
	})

	select {
	case err := <-errChan:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
