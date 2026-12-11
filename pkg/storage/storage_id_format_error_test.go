package storage

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation"
)

func TestValidateIDFormatStrict_NamesAcceptedPrefix_GH2724(t *testing.T) {
	t.Parallel()
	validator := validation.NewIDValidator(t.TempDir())
	if err := validator.LoadPatterns(); err != nil {
		t.Fatalf("LoadPatterns failed: %v", err)
	}

	err := ValidateIDFormatStrict(validator, "TSPEC-EXAMPLE-001", "technical_spec")
	if err == nil {
		t.Fatal("expected invalid ID format error for TSPEC-EXAMPLE-001, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "invalid ID format for kind technical_spec: TSPEC-EXAMPLE-001") {
		t.Errorf("error missing base message: %q", msg)
	}
	if !strings.Contains(msg, "TSP-") {
		t.Errorf("error should name accepted prefix TSP-, got: %q", msg)
	}
	if !strings.Contains(msg, "expected ") {
		t.Errorf("error should include expected hint, got: %q", msg)
	}

	if okErr := ValidateIDFormatStrict(validator, "TSP-EXAMPLE-001", "technical_spec"); okErr != nil {
		t.Errorf("expected valid ID TSP-EXAMPLE-001 to pass, got: %v", okErr)
	}
}

func TestFormatInvalidIDFormatError_NilValidatorFallback(t *testing.T) {
	t.Parallel()
	err := formatInvalidIDFormatError(nil, "custom_kind", "BAD-001")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	want := "invalid ID format for kind custom_kind: BAD-001"
	if err.Error() != want {
		t.Errorf("got %q, want %q", err.Error(), want)
	}
}
