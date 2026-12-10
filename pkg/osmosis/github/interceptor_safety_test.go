package github

import (
	"errors"
	"testing"
)

func TestInterceptor_NilReceiverBlankToolAndNilContextGuards(t *testing.T) {
	t.Parallel()

	var nilInterceptor *Interceptor
	if _, err := nilInterceptor.Execute(nil, []string{"status"}); !errors.Is(err, ErrInvalidToolName) {
		t.Fatalf("expected ErrInvalidToolName for nil receiver, got %v", err)
	}

	blankTool := NewInterceptor("   ", nil, nil)
	if _, err := blankTool.Execute(nil, []string{"status"}); !errors.Is(err, ErrInvalidToolName) {
		t.Fatalf("expected ErrInvalidToolName for blank tool name, got %v", err)
	}

	// Nil context must default to context.Background() without panicking.
	if _, err := NewInterceptor("true", stubLimiter{allow: true}, nil).Execute(nil, nil); err != nil {
		t.Fatalf("expected nil-context Execute(true) to succeed, got %v", err)
	}
}
