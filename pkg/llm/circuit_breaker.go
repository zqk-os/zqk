package llm

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
)

// CircuitState represents the state of an LLM provider endpoint circuit breaker.
type CircuitState string

const (
	// CircuitClosed allows requests through normally while tracking consecutive failures.
	CircuitClosed CircuitState = "closed"
	// CircuitOpen fails fast without calling the downstream provider until ResetTimeout elapses.
	CircuitOpen CircuitState = "open"
	// CircuitHalfOpen permits a bounded number of probe requests to verify endpoint recovery.
	CircuitHalfOpen CircuitState = "half_open"

	// DefaultCircuitFailureThreshold is the default consecutive failure count before opening.
	DefaultCircuitFailureThreshold = 3
	// DefaultCircuitResetTimeout is the default cool-down before transitioning from open to half-open.
	DefaultCircuitResetTimeout = 30 * time.Second
	// DefaultCircuitHalfOpenProbes is the default number of concurrent probes permitted in half-open.
	DefaultCircuitHalfOpenProbes = 1

	// MetricLLMCircuitBreakerOpenTotal increments whenever a request is rejected by an open breaker.
	MetricLLMCircuitBreakerOpenTotal = "llm.circuit_breaker.open_rejections_total"
)

// ErrCircuitOpen is returned when a provider endpoint circuit breaker is open.
var ErrCircuitOpen = errors.New("llm provider circuit breaker is open")

// CircuitOpenError provides structured context when a call is rejected by an open breaker.
type CircuitOpenError struct {
	Endpoint   string
	State      CircuitState
	RetryAfter time.Duration
}

// Error returns a clear, actionable message naming the endpoint and breaker state.
func (e *CircuitOpenError) Error() string {
	ep := strings.TrimSpace(e.Endpoint)
	if ep == "" {
		ep = "unknown"
	}
	if e.RetryAfter > 0 {
		return fmt.Sprintf("provider endpoint %q circuit breaker is %s (retry after %s)", ep, e.State, e.RetryAfter.Round(time.Millisecond))
	}
	return fmt.Sprintf("provider endpoint %q circuit breaker is %s", ep, e.State)
}

// Unwrap allows errors.Is(err, ErrCircuitOpen).
func (e *CircuitOpenError) Unwrap() error {
	return ErrCircuitOpen
}

// CircuitBreakerConfig tunes a per-endpoint circuit breaker.
type CircuitBreakerConfig struct {
	FailureThreshold int
	ResetTimeout     time.Duration
	HalfOpenMaxProbe int
}

// CircuitBreakerSnapshot is an immutable observability view of a breaker for doctor & metrics.
type CircuitBreakerSnapshot struct {
	Endpoint            string       `json:"endpoint" yaml:"endpoint"`
	State               CircuitState `json:"state" yaml:"state"`
	ConsecutiveFailures int          `json:"consecutive_failures" yaml:"consecutive_failures"`
	TotalFailures       int64        `json:"total_failures" yaml:"total_failures"`
	TotalSuccesses      int64        `json:"total_successes" yaml:"total_successes"`
	FailureThreshold    int          `json:"failure_threshold" yaml:"failure_threshold"`
	ResetTimeoutMs      int64        `json:"reset_timeout_ms" yaml:"reset_timeout_ms"`
	OpenedAt            time.Time    `json:"opened_at,omitempty" yaml:"opened_at,omitempty"`
	LastFailureAt       time.Time    `json:"last_failure_at,omitempty" yaml:"last_failure_at,omitempty"`
}

// CircuitBreaker implements a thread-safe closed/open/half-open state machine per provider endpoint.
type CircuitBreaker struct {
	mu                  sync.Mutex
	endpoint            string
	state               CircuitState
	failureThreshold    int
	resetTimeout        time.Duration
	halfOpenMaxProbe    int
	consecutiveFailures int
	halfOpenInFlight    int
	totalFailures       int64
	totalSuccesses      int64
	openedAt            time.Time
	lastFailureAt       time.Time
	nowFn               func() time.Time
}

// NewCircuitBreaker constructs a circuit breaker with safe defaults for unset config fields.
func NewCircuitBreaker(endpoint string, cfg CircuitBreakerConfig) *CircuitBreaker {
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = DefaultCircuitFailureThreshold
	}
	resetTimeout := cfg.ResetTimeout
	if resetTimeout <= 0 {
		resetTimeout = DefaultCircuitResetTimeout
	}
	halfOpenProbes := cfg.HalfOpenMaxProbe
	if halfOpenProbes <= 0 {
		halfOpenProbes = DefaultCircuitHalfOpenProbes
	}
	return &CircuitBreaker{
		endpoint:         strings.TrimSpace(endpoint),
		state:            CircuitClosed,
		failureThreshold: threshold,
		resetTimeout:     resetTimeout,
		halfOpenMaxProbe: halfOpenProbes,
		nowFn:            time.Now,
	}
}

// SetClock overrides the time source for deterministic unit testing.
func (cb *CircuitBreaker) SetClock(fn func() time.Time) {
	if cb == nil || fn == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.nowFn = fn
}

func (cb *CircuitBreaker) now() time.Time {
	if cb.nowFn != nil {
		return cb.nowFn()
	}
	return time.Now()
}

// Allow checks whether a request may proceed through the breaker.
// Returns *CircuitOpenError (wrapping ErrCircuitOpen) when the breaker is open or half-open probes are saturated.
func (cb *CircuitBreaker) Allow() error {
	if cb == nil {
		return nil
	}
	return concurrency.WithLocked(&cb.mu, func() error {

		now := cb.now()
		switch cb.state {
		case CircuitClosed:
			return nil
		case CircuitOpen:
			elapsed := now.Sub(cb.openedAt)
			if elapsed >= cb.resetTimeout {
				cb.state = CircuitHalfOpen
				cb.halfOpenInFlight = 1
				return nil
			}
			return &CircuitOpenError{
				Endpoint:   cb.endpoint,
				State:      CircuitOpen,
				RetryAfter: cb.resetTimeout - elapsed,
			}
		case CircuitHalfOpen:
			if cb.halfOpenInFlight < cb.halfOpenMaxProbe {
				cb.halfOpenInFlight++
				return nil
			}
			return &CircuitOpenError{
				Endpoint: cb.endpoint,
				State:    CircuitHalfOpen,
			}
		default:
			return nil
		}
	})
}

// RecordSuccess transitions half-open breakers back to closed and clears consecutive failures.
func (cb *CircuitBreaker) RecordSuccess() {
	if cb == nil {
		return
	}
	concurrency.DoLocked(&cb.mu, func() {

		cb.totalSuccesses++
		cb.consecutiveFailures = 0
		if cb.state == CircuitHalfOpen {
			cb.halfOpenInFlight = 0
			cb.state = CircuitClosed
			cb.openedAt = time.Time{}
		}
	})
}

// RecordFailure increments failure counters and opens the breaker when the threshold is reached
// (or immediately re-opens if a half-open probe fails).
func (cb *CircuitBreaker) RecordFailure() {
	if cb == nil {
		return
	}
	concurrency.DoLocked(&cb.mu, func() {

		now := cb.now()
		cb.totalFailures++
		cb.consecutiveFailures++
		cb.lastFailureAt = now

		if cb.state == CircuitHalfOpen {
			cb.halfOpenInFlight = 0
			cb.state = CircuitOpen
			cb.openedAt = now
			return
		}

		if cb.consecutiveFailures >= cb.failureThreshold {
			cb.state = CircuitOpen
			cb.openedAt = now
		}
	})
}

// State returns the effective current state (accounting for cool-down expiry).
func (cb *CircuitBreaker) State() CircuitState {
	if cb == nil {
		return CircuitClosed
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == CircuitOpen && cb.now().Sub(cb.openedAt) >= cb.resetTimeout {
		return CircuitHalfOpen
	}
	return cb.state
}

// Reset restores the breaker to closed with zero consecutive failures.
func (cb *CircuitBreaker) Reset() {
	if cb == nil {
		return
	}
	concurrency.DoLocked(&cb.mu, func() {
		cb.state = CircuitClosed
		cb.consecutiveFailures = 0
		cb.halfOpenInFlight = 0
		cb.openedAt = time.Time{}
	})
}

// Snapshot returns an immutable point-in-time view of this circuit breaker.
func (cb *CircuitBreaker) Snapshot() CircuitBreakerSnapshot {
	if cb == nil {
		return CircuitBreakerSnapshot{State: CircuitClosed}
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()

	effectiveState := cb.state
	if effectiveState == CircuitOpen && cb.now().Sub(cb.openedAt) >= cb.resetTimeout {
		effectiveState = CircuitHalfOpen
	}
	return CircuitBreakerSnapshot{
		Endpoint:            cb.endpoint,
		State:               effectiveState,
		ConsecutiveFailures: cb.consecutiveFailures,
		TotalFailures:       cb.totalFailures,
		TotalSuccesses:      cb.totalSuccesses,
		FailureThreshold:    cb.failureThreshold,
		ResetTimeoutMs:      cb.resetTimeout.Milliseconds(),
		OpenedAt:            cb.openedAt,
		LastFailureAt:       cb.lastFailureAt,
	}
}

var (
	breakerRegistryMu sync.RWMutex
	breakerRegistry   = map[string]*CircuitBreaker{}
)

func normalizeBreakerEndpoint(endpoint string) string {
	norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(endpoint), "/"))
	if norm == "" {
		return "default"
	}
	return norm
}

// GetCircuitBreaker returns (or initializes) the shared circuit breaker for a provider endpoint.
func GetCircuitBreaker(endpoint string) *CircuitBreaker {
	key := normalizeBreakerEndpoint(endpoint)
	breakerRegistryMu.RLock()
	cb, ok := breakerRegistry[key]
	breakerRegistryMu.RUnlock()
	if ok {
		return cb
	}

	breakerRegistryMu.Lock()
	defer breakerRegistryMu.Unlock()
	if existing, exists := breakerRegistry[key]; exists {
		return existing
	}
	cb = NewCircuitBreaker(key, CircuitBreakerConfig{})
	breakerRegistry[key] = cb
	return cb
}

// CircuitBreakerSnapshots returns a deterministic sorted snapshot of all tracked endpoint breakers
// for inspection by `zqk system doctor`, `zqk llm test`, and telemetry exporters.
func CircuitBreakerSnapshots() []CircuitBreakerSnapshot {
	breakerRegistryMu.RLock()
	breakers := make([]*CircuitBreaker, 0, len(breakerRegistry))
	for _, cb := range breakerRegistry {
		breakers = append(breakers, cb)
	}
	breakerRegistryMu.RUnlock()

	out := make([]CircuitBreakerSnapshot, 0, len(breakers))
	for _, cb := range breakers {
		out = append(out, cb.Snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Endpoint < out[j].Endpoint
	})
	return out
}

// ResetCircuitBreakers clears all registered circuit breakers (intended for tests).
func ResetCircuitBreakers() {
	breakerRegistryMu.Lock()
	defer breakerRegistryMu.Unlock()
	breakerRegistry = map[string]*CircuitBreaker{}
}
