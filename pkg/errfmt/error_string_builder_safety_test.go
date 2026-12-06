package errfmt

import "testing"

func TestErrorStringBuilder_NilReceiverChainingSafety(t *testing.T) {
	t.Parallel()

	var nilBuilder *ErrorStringBuilder

	gotWith := nilBuilder.With("step %d", 1).Build()
	if gotWith != "step 1" {
		t.Fatalf("nilBuilder.With() = %q, want %q", gotWith, "step 1")
	}

	gotDefault := nilBuilder.AndOrDefault("   ", "fallback").Build()
	if gotDefault != "fallback" {
		t.Fatalf("nilBuilder.AndOrDefault() = %q, want %q", gotDefault, "fallback")
	}

	if gotFalse := nilBuilder.AndIfTrue(false, "skipped"); gotFalse != nil {
		t.Fatalf("nilBuilder.AndIfTrue(false) = %v, want nil", gotFalse)
	}
	gotTrue := nilBuilder.AndIfTrue(true, "included %s", "ok").Build()
	if gotTrue != "included ok" {
		t.Fatalf("nilBuilder.AndIfTrue(true) = %q, want %q", gotTrue, "included ok")
	}
}
