package verification_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/kernel/verification"
)

func TestEngine_NilOrganizerAndDefaultTopologyFallback(t *testing.T) {
	eng := verification.NewEngine()
	ctx := context.Background()

	if err := eng.ValidateOrganizer(nil); !errors.Is(err, verification.ErrNilOrganizer) {
		t.Fatalf("expected ErrNilOrganizer from ValidateOrganizer(nil), got %v", err)
	}
	if _, err := eng.Execute(ctx, nil); !errors.Is(err, verification.ErrNilOrganizer) {
		t.Fatalf("expected ErrNilOrganizer from Execute(nil), got %v", err)
	}

	// Unknown topology mode falls back to sequential execution; nil Verify passes cleanly.
	var order []string
	org := &verification.ExecutionOrganizer{
		TestCaseID: "TST-DEFAULT-FALLBACK",
		Mode:       verification.TopologyMode("custom_unknown"),
		Stages: []verification.VerificationStage{
			{
				ID:       "STAGE-NIL-VERIFY",
				Category: verification.CategoryStaticFloor,
				Timeout:  50 * time.Millisecond,
				Verify:   nil,
			},
			{
				ID:       "STAGE-SECOND",
				Category: verification.CategoryOperationalProof,
				Verify: func(ctx context.Context) error {
					order = append(order, "second")
					return nil
				},
			},
		},
	}

	report, err := eng.Execute(ctx, org)
	if err != nil {
		t.Fatalf("Execute default fallback failed: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected Passed=true, got false")
	}
	if len(order) != 1 || order[0] != "second" {
		t.Fatalf("expected order [second], got %v", order)
	}
}

func TestEngine_SequentialFailureAndPanicStopEarly(t *testing.T) {
	eng := verification.NewEngine()
	ctx := context.Background()

	t.Run("stops on first error", func(t *testing.T) {
		ranThird := false
		org := &verification.ExecutionOrganizer{
			TestCaseID: "TST-SEQ-FAIL",
			Mode:       verification.TopologySequential,
			Stages: []verification.VerificationStage{
				{
					ID:       "SEQ-1",
					Category: verification.CategoryStaticFloor,
					Verify:   func(ctx context.Context) error { return nil },
				},
				{
					ID:       "SEQ-2",
					Category: verification.CategoryOperationalProof,
					Verify:   func(ctx context.Context) error { return errors.New("boom") },
				},
				{
					ID:       "SEQ-3",
					Category: verification.CategoryNegativeInvariant,
					Verify: func(ctx context.Context) error {
						ranThird = true
						return nil
					},
				},
			},
		}

		report, err := eng.Execute(ctx, org)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if report.Passed {
			t.Fatal("expected report.Passed=false")
		}
		if ranThird {
			t.Fatal("expected sequential execution to stop after SEQ-2 failure")
		}
		if report.StageResults["SEQ-3"] != nil {
			t.Fatal("expected SEQ-3 not to be recorded after early stop")
		}
	})

	t.Run("catches panic and stops early", func(t *testing.T) {
		org := &verification.ExecutionOrganizer{
			TestCaseID: "TST-SEQ-PANIC",
			Mode:       verification.TopologySequential,
			Stages: []verification.VerificationStage{
				{
					ID:       "SEQ-PANIC-1",
					Category: verification.CategoryNegativeInvariant,
					Verify: func(ctx context.Context) error {
						panic("sequential panic")
					},
				},
				{
					ID:       "SEQ-PANIC-2",
					Category: verification.CategoryOperationalProof,
					Verify:   func(ctx context.Context) error { return nil },
				},
			},
		}

		report, err := eng.Execute(ctx, org)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if report.Passed || report.PanicsCaught != 1 {
			t.Fatalf("expected Passed=false PanicsCaught=1, got Passed=%v PanicsCaught=%d", report.Passed, report.PanicsCaught)
		}
		if !errors.Is(report.StageResults["SEQ-PANIC-1"].Error, verification.ErrStagePanic) {
			t.Fatalf("expected ErrStagePanic, got %v", report.StageResults["SEQ-PANIC-1"].Error)
		}
	})
}

func TestEngine_HybridDAGUpstreamFailureAndPanicSkipDependents(t *testing.T) {
	eng := verification.NewEngine()
	ctx := context.Background()

	org := &verification.ExecutionOrganizer{
		TestCaseID: "TST-DAG-SKIP",
		Mode:       verification.TopologyHybridDAG,
		Stages: []verification.VerificationStage{
			{
				ID:       "DAG-ROOT-PANIC",
				Category: verification.CategoryStaticFloor,
				Verify: func(ctx context.Context) error {
					panic("root failure")
				},
			},
			{
				ID:        "DAG-CHILD-SKIPPED",
				Category:  verification.CategoryOperationalProof,
				DependsOn: []string{"DAG-ROOT-PANIC"},
				Verify: func(ctx context.Context) error {
					t.Error("dependent stage should not execute when upstream panicked")
					return nil
				},
			},
		},
	}

	report, err := eng.Execute(ctx, org)
	if err != nil {
		t.Fatalf("Execute hybrid DAG failed: %v", err)
	}
	if report.Passed {
		t.Fatal("expected report.Passed=false")
	}
	if report.PanicsCaught != 1 {
		t.Fatalf("expected PanicsCaught=1, got %d", report.PanicsCaught)
	}
	child := report.StageResults["DAG-CHILD-SKIPPED"]
	if child == nil || child.Passed || child.Error == nil || !strings.Contains(child.Error.Error(), "upstream dependency failure") {
		t.Fatalf("expected skipped upstream dependency failure for child, got %+v", child)
	}
}
