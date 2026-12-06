package metabolism

import (
	"testing"
)

func TestDualStreamRouter_NilAndTraceTraversalGuards(t *testing.T) {
	var nilRouter *DualStreamRouter
	if nilRouter.OutputDir() != "" {
		t.Fatal("expected empty OutputDir from nil router")
	}
	if err := nilRouter.RouteFinding(Finding{ID: "F1", Lens: "L", Severity: "E1", Title: "T"}); err == nil {
		t.Fatal("expected error from nil RouteFinding")
	}
	if err := nilRouter.RouteScorecard(Scorecard{}); err == nil {
		t.Fatal("expected error from nil RouteScorecard")
	}
	if err := nilRouter.RouteTrace("a.json", []byte("{}")); err == nil {
		t.Fatal("expected error from nil RouteTrace")
	}
	if err := nilRouter.EmitSummary("hi"); err == nil {
		t.Fatal("expected error from nil EmitSummary")
	}

	router, err := NewDualStreamRouter(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewDualStreamRouter: %v", err)
	}

	// Whitespace-only mandatory fields must fail validation.
	if err := router.RouteFinding(Finding{ID: "  ", Lens: "L", Severity: "E1", Title: "T"}); err != ErrFindingInvalid {
		t.Fatalf("expected ErrFindingInvalid for whitespace ID, got %v", err)
	}

	// Unsafe trace filenames must be rejected.
	for _, bad := range []string{"", "   ", ".", "..", "../escape.txt", "sub/file.txt", "a\\b.txt", "bad\x00.txt"} {
		if err := router.RouteTrace(bad, []byte("x")); err == nil {
			t.Errorf("RouteTrace(%q) unexpectedly succeeded", bad)
		}
	}

	if err := router.RouteTrace("ok.log", []byte("trace-ok")); err != nil {
		t.Fatalf("RouteTrace valid failed: %v", err)
	}
}
