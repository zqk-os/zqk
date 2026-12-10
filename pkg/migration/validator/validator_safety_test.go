package validator

import "testing"

func TestValidatorSafetyAndDeterministicOrder(t *testing.T) {
	t.Parallel()

	var nilErr *ValidationError
	if got := nilErr.Error(); got != "" {
		t.Fatalf("nil ValidationError.Error() = %q, want empty", got)
	}

	v := NewValidator()
	errs := v.ValidateReferences(map[string]bool{
		"REF-C": false,
		"REF-A": false,
		"REF-B": true,
		"REF-0": false,
	})
	if len(errs) != 3 {
		t.Fatalf("expected 3 unresolved errors, got %d", len(errs))
	}
	want := []string{
		"unresolved reference: REF-0",
		"unresolved reference: REF-A",
		"unresolved reference: REF-C",
	}
	for i, w := range want {
		if errs[i].Message != w {
			t.Fatalf("errs[%d].Message = %q, want %q", i, errs[i].Message, w)
		}
	}
}
