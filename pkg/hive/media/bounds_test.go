package media

import (
	"bytes"
	"strings"
	"testing"
)

func TestReadBoundedErrorBody_CapsAtLimit(t *testing.T) {
	oversized := bytes.Repeat([]byte("e"), maxMediaErrorBodyBytes+4096)
	got, err := readBoundedErrorBody(bytes.NewReader(oversized))
	if err != nil {
		t.Fatalf("readBoundedErrorBody unexpected error: %v", err)
	}
	if len(got) != maxMediaErrorBodyBytes {
		t.Fatalf("len(got) = %d, want %d", len(got), maxMediaErrorBodyBytes)
	}
}

func TestReadBoundedPayload_WithinAndOverLimit(t *testing.T) {
	const limit = 128

	okData := bytes.Repeat([]byte("a"), limit)
	got, err := readBoundedPayload(bytes.NewReader(okData), limit)
	if err != nil {
		t.Fatalf("within-limit read failed: %v", err)
	}
	if len(got) != limit {
		t.Fatalf("len(got) = %d, want %d", len(got), limit)
	}

	overData := bytes.Repeat([]byte("b"), limit+1)
	if _, err := readBoundedPayload(bytes.NewReader(overData), limit); err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("expected exceeded error for oversized payload, got: %v", err)
	}
}
