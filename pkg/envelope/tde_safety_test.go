package envelope_test

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/envelope"
)

func TestTDEEnvelope_ValidateRejectsWhitespaceStatus(t *testing.T) {
	env := &envelope.TDEEnvelope{
		ID:     "env-ws-1",
		Status: envelope.Status("   \t\n  "),
	}
	if err := env.Validate(); err == nil {
		t.Fatalf("expected whitespace-only status to fail Validate()")
	}
	if _, err := envelope.ParseTDEEnvelope([]byte(`{"id":"env-ws-2","status":"   "}`)); err == nil {
		t.Fatalf("expected ParseTDEEnvelope to reject whitespace-only status")
	}
}
