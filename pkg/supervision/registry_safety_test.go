package supervision

import "testing"

func TestExemplarRegistry_NilAndZeroValueSafety(t *testing.T) {
	t.Parallel()

	var nilReg *ExemplarRegistry
	nilReg.Register("testing", CanonicalExemplar{Title: "Ignored"})
	if got := nilReg.Resolve("testing"); got != nil {
		t.Fatalf("expected nil from nil ExemplarRegistry.Resolve, got %+v", got)
	}

	var zeroReg ExemplarRegistry
	zeroReg.Register("   ", CanonicalExemplar{Title: "BlankCategory"})
	zeroReg.Register("Security", CanonicalExemplar{
		Category: "security",
		Title:    "Constant-Time Compare",
	})
	if got := zeroReg.Resolve("   "); len(got) != 0 {
		t.Fatalf("expected empty result for blank category, got %+v", got)
	}
	got := zeroReg.Resolve("security")
	if len(got) != 1 || got[0].Title != "Constant-Time Compare" {
		t.Fatalf("expected zero-value registry to initialize and resolve exemplar, got %+v", got)
	}
}
