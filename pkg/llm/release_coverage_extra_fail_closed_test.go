package llm

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReleaseCoverageExtraConnectionRefused(t *testing.T) {
	if IsConnectionRefusedError(nil) {
		t.Fatal("nil error reported as connection refused")
	}
	if !IsConnectionRefusedError(syscall.ECONNREFUSED) {
		t.Fatal("ECONNREFUSED was not recognized")
	}
	if !IsConnectionRefusedError(fmt.Errorf("dial tcp: %w", syscall.ECONNREFUSED)) {
		t.Fatal("wrapped ECONNREFUSED was not recognized")
	}
	if !IsConnectionRefusedError(errors.New("dial tcp 127.0.0.1:1: connect: Connection Refused")) {
		t.Fatal("connection refused message was not recognized")
	}
	if !IsConnectionRefusedError(errors.New("connectex: No connection could be made because the target machine actively refused it")) {
		t.Fatal("Windows connection failure was not recognized")
	}
	if IsConnectionRefusedError(errors.New("timeout")) {
		t.Fatal("timeout reported as connection refused")
	}
}

func TestReleaseCoverageExtraWrapFailClosedError(t *testing.T) {
	client := &ResilientClient{provider: "openai", endpoint: "http://127.0.0.1:8080"}
	if err := client.wrapFailClosedError(nil, nil); err != nil {
		t.Fatalf("nil error wrapped as %v", err)
	}

	notListening := &ServerNotListeningError{Address: "local"}
	if err := client.wrapFailClosedError(notListening, nil); err != notListening {
		t.Fatalf("server-not-listening error changed: %v", err)
	}
	open := &CircuitOpenError{Endpoint: "local"}
	if err := client.wrapFailClosedError(open, nil); err != open {
		t.Fatalf("circuit-open error changed: %v", err)
	}
	timeout := &TimeoutError{Duration: time.Second}
	if err := client.wrapFailClosedError(timeout, nil); err != timeout {
		t.Fatalf("timeout error changed: %v", err)
	}
	if err := client.wrapFailClosedError(ErrCapabilityUnsupported, nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("unsupported capability error changed: %v", err)
	}

	refused := client.wrapFailClosedError(errors.New("connection refused"), nil)
	var serverErr *ServerNotListeningError
	if !errors.As(refused, &serverErr) || serverErr.Address != "http://127.0.0.1:8080" {
		t.Fatalf("refused connection error = %#v", refused)
	}
	breaker := NewCircuitBreaker("http://127.0.0.1:8080", CircuitBreakerConfig{})
	refused = client.wrapFailClosedError(syscall.ECONNREFUSED, breaker)
	if !errors.As(refused, &serverErr) || serverErr.BreakerState != breaker.State() {
		t.Fatalf("refused connection with breaker = %#v", refused)
	}

	anonymous := &ResilientClient{}
	original := errors.New("connection refused")
	if err := anonymous.wrapFailClosedError(original, nil); err != original {
		t.Fatalf("refused connection without address changed: %v", err)
	}

	generic := errors.New("upstream failed")
	wrapped := client.wrapFailClosedError(generic, breaker)
	if !errors.Is(wrapped, generic) || !strings.Contains(wrapped.Error(), `provider "openai" failed`) || !strings.Contains(wrapped.Error(), "circuit_breaker=") {
		t.Fatalf("generic failure = %v", wrapped)
	}
	if err := anonymous.wrapFailClosedError(generic, nil); err != generic {
		t.Fatalf("generic failure without provider changed: %v", err)
	}
	unknown := anonymous.wrapFailClosedError(generic, breaker)
	if !strings.Contains(unknown.Error(), `provider "unknown" failed`) {
		t.Fatalf("failure with breaker only = %v", unknown)
	}
	endpointOnly := (&ResilientClient{endpoint: "http://llm.local"}).wrapFailClosedError(generic, nil)
	if !strings.Contains(endpointOnly.Error(), `provider "http://llm.local" failed`) {
		t.Fatalf("endpoint provider label = %v", endpointOnly)
	}
}
