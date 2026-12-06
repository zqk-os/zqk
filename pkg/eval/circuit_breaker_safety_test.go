package eval

import (
	"context"
	"math"
	"testing"
)

func TestQualityCircuitBreaker_RejectsNaNAndInfBypass(t *testing.T) {
	cfg := DefaultQualityCircuitBreakerConfig()
	cfg.MaxAllowedRegressionDelta = math.NaN()
	if _, err := NewQualityCircuitBreaker(cfg); err == nil {
		t.Fatal("expected error for NaN MaxAllowedRegressionDelta")
	}
	cfg.MaxAllowedRegressionDelta = math.Inf(1)
	if _, err := NewQualityCircuitBreaker(cfg); err == nil {
		t.Fatal("expected error for +Inf MaxAllowedRegressionDelta")
	}

	cb, err := NewQualityCircuitBreaker(DefaultQualityCircuitBreakerConfig())
	if err != nil {
		t.Fatalf("NewQualityCircuitBreaker failed: %v", err)
	}
	if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: 0.9}); err != nil {
		t.Fatalf("SetBaseline failed: %v", err)
	}

	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.1} {
		if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: bad}); err == nil {
			t.Errorf("SetBaseline(%v): expected error, got nil", bad)
		}
		if _, err := cb.RecordEvaluation(&RegressionScorecard{CompositeScore: bad}); err == nil {
			t.Errorf("RecordEvaluation(%v): expected error, got nil", bad)
		}
	}
}

func TestBenchmarkRegressionGateAndDefaultExecutor_NilGuards(t *testing.T) {
	var nilGate *BenchmarkRegressionGate
	if _, err := nilGate.Evaluate(context.Background(), &RegressionScorecard{CompositeScore: 0.9}); err == nil {
		t.Fatal("expected error for nil BenchmarkRegressionGate")
	}

	cb, err := NewQualityCircuitBreaker(DefaultQualityCircuitBreakerConfig())
	if err != nil {
		t.Fatal(err)
	}
	gate, err := NewBenchmarkRegressionGate(cb)
	if err != nil {
		t.Fatal(err)
	}
	res, err := gate.Evaluate(nil, &RegressionScorecard{CompositeScore: 0.9}) //nolint:staticcheck // testing nil ctx guard
	if err != nil || !res.Passed {
		t.Fatalf("expected nil ctx Evaluate to succeed, got res=%+v err=%v", res, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := DefaultScenarioExecutor(ctx, Scenario{ID: "s1"}); err == nil {
		t.Fatal("expected canceled ctx error from DefaultScenarioExecutor")
	}

	if _, err := NewAutoEvalGate(GateConfig{MinPassRate: math.NaN(), MaxVariance: 0.1}); err == nil {
		t.Fatal("expected error for NaN MinPassRate")
	}
	if _, err := NewAutoEvalGate(GateConfig{MinPassRate: 0.8, MaxVariance: math.NaN()}); err == nil {
		t.Fatal("expected error for NaN MaxVariance")
	}

	var nilFilter *CanaryProbeFilter
	if err := nilFilter.CheckDispatch(context.Background(), true); err == nil {
		t.Fatal("expected error for nil CanaryProbeFilter")
	}
}
