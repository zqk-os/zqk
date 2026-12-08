package wsobs

import (
	"math"
	"testing"
)

func TestHeuristicValidate_RejectsNaNAndInf(t *testing.T) {
	t.Parallel()

	h := &Heuristic{Name: "range", Field: "score", Min: 0, Max: 100, HardFail: true}

	for _, bad := range []any{math.NaN(), float32(math.NaN()), math.Inf(1), math.Inf(-1)} {
		ms := NewMetricSet("id-nan", "nan")
		ms.Add("score", bad, nil)
		if err := h.Validate(ms); err == nil {
			t.Fatalf("expected violation for %v, got nil", bad)
		}
	}
}

func TestWSObs_NilReceiverGuards(t *testing.T) {
	t.Parallel()

	var nilMS *MetricSet
	if nilMS.Add("k", 1, nil) {
		t.Fatal("expected false on nil MetricSet.Add")
	}

	var nilRes *MetricSetResult
	if nilRes.Valid() {
		t.Fatal("expected false on nil MetricSetResult.Valid")
	}
	nilRes.AddError("ignored", 1)

	var nilViolation *HeuristicViolation
	if nilViolation.Error() == "" {
		t.Fatal("expected non-empty error string for nil HeuristicViolation")
	}

	var nilH *Heuristic
	if err := nilH.Validate(NewMetricSet("id", "lbl")); err == nil {
		t.Fatal("expected error on nil Heuristic.Validate")
	}
}
