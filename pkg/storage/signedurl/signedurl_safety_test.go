package signedurl

import (
	"errors"
	"testing"
	"time"
)

func TestSigner_SafetyGuards(t *testing.T) {
	// Nil receiver and empty secret fail closed
	var nilSigner *Signer
	if _, err := nilSigner.Generate("a.txt", time.Minute); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("expected ErrEmptySecret on nil Generate, got %v", err)
	}
	if _, err := nilSigner.Validate("path=a.txt&expires=1&sig=x"); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("expected ErrEmptySecret on nil Validate, got %v", err)
	}

	emptySecret := NewSigner("")
	if _, err := emptySecret.Generate("a.txt", time.Minute); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("expected ErrEmptySecret for empty secret Generate, got %v", err)
	}
	if _, err := emptySecret.Validate("path=a.txt&expires=1&sig=x"); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("expected ErrEmptySecret for empty secret Validate, got %v", err)
	}

	// Zero-value clock must not panic
	zeroClock := &Signer{secret: []byte("test-secret")}
	signed, err := zeroClock.Generate("doc.pdf", time.Minute)
	if err != nil {
		t.Fatalf("zero-clock Generate failed: %v", err)
	}
	if got, err := zeroClock.Validate(signed); err != nil || got != "doc.pdf" {
		t.Fatalf("zero-clock Validate failed: got=%q err=%v", got, err)
	}

	// Empty path or non-positive TTL rejected
	s := NewSigner("test-secret")
	if _, err := s.Generate("", time.Minute); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for empty path, got %v", err)
	}
	if _, err := s.Generate("a.txt", 0); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for zero ttl, got %v", err)
	}
	if _, err := s.Generate("a.txt", -time.Second); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for negative ttl, got %v", err)
	}

	// Duplicate query parameters (HTTP parameter pollution) rejected
	if _, err := s.Validate(signed + "&path=evil.txt"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for duplicate path param, got %v", err)
	}
	if _, err := s.Validate(signed + "&sig=deadbeef"); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("expected ErrInvalidFormat for duplicate sig param, got %v", err)
	}
}
