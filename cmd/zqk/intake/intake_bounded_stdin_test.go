package intake

import (
	"bytes"
	"strings"
	"testing"
)

func TestReadBoundedIntakeInput_EnforcesSizeCeiling(t *testing.T) {
	if s, err := readBoundedIntakeInput(nil); err != nil || s != "" {
		t.Fatalf("expected empty string for nil reader, got (%q, %v)", s, err)
	}

	okInput := "build a metrics exporter"
	got, err := readBoundedIntakeInput(strings.NewReader(okInput))
	if err != nil || got != okInput {
		t.Fatalf("expected %q, got (%q, %v)", okInput, got, err)
	}

	oversized := bytes.Repeat([]byte("a"), maxIntakeStdinBytes+1)
	if _, err := readBoundedIntakeInput(bytes.NewReader(oversized)); err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("expected oversized payload rejection, got: %v", err)
	}
}
