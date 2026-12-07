package verification_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/kernel/verification"
)

func TestEngine_EdgeCoverage(t *testing.T) {
	eng := verification.NewEngine()
	ctx := context.Background()

	t.Run("nil organizer returns ErrNilOrganizer", func(t *testing.T) {
		report, err := eng.Execute(ctx, nil)
		if report != nil {
			t.Fatalf("expected nil report, got %+v", report)
		}
		if !errors.Is(err, verification.ErrNilOrganizer) {
			t.Fatalf("expected ErrNilOrganizer, got %v", err)
		}
	})

	t.Run("sequential mode stops on failure and catches panic", func(t *testing.T) {
		secondRan := false
		org := &verification.ExecutionOrganizer{
			TestCaseID: "TST-SEQ-FAIL",
			Mode:       verification.TopologySequential,
			Stages: []verification.VerificationStage{
				{
					ID:       "S1-PASS-NIL",
					Category: verification.CategoryStaticFloor,
					Timeout:  2 * time.Second,
					Verify:   nil,
				},
				{
					ID:       "S2-PANIC",
					Category: verification.CategoryNegativeInvariant,
					Verify: func(ctx context.Context) error {
						panic("sequential boom")
					},
				},
				{
					ID:       "S3-SKIPPED",
					Category: verification.CategoryOperationalProof,
					Verify: func(ctx context.Context) error {
						secondRan = true
						return nil
					},
				},
			},
		}

		report, err := eng.Execute(ctx, org)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Passed {
			t.Fatal("expected report to fail")
		}
		if report.PanicsCaught != 1 {
			t.Fatalf("expected 1 panic caught, got %d", report.PanicsCaught)
		}
		if secondRan {
			t.Fatal("expected sequential execution to stop after failing stage")
		}
		if !report.StageResults["S1-PASS-NIL"].Passed {
			t.Fatal("expected nil Verify stage to pass")
		}
	})

	t.Run("unknown topology mode defaults to sequential", func(t *testing.T) {
		var order []string
		org := &verification.ExecutionOrganizer{
			TestCaseID: "TST-DEFAULT-SEQ",
			Mode:       verification.TopologyMode("custom_unknown"),
			Stages: []verification.VerificationStage{
				{
					ID:       "D1",
					Category: verification.CategoryStaticFloor,
					Verify: func(ctx context.Context) error {
						order = append(order, "D1")
						return nil
					},
				},
				{
					ID:       "D2",
					Category: verification.CategoryOperationalProof,
					Verify: func(ctx context.Context) error {
						order = append(order, "D2")
						return errors.New("d2 failed")
					},
				},
			},
		}

		report, err := eng.Execute(ctx, org)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Passed {
			t.Fatal("expected report to fail")
		}
		if len(order) != 2 || order[0] != "D1" || order[1] != "D2" {
			t.Fatalf("expected sequential order [D1 D2], got %v", order)
		}
	})

	t.Run("hybrid DAG skips downstream stages on upstream panic", func(t *testing.T) {
		org := &verification.ExecutionOrganizer{
			TestCaseID: "TST-DAG-SKIP",
			Mode:       verification.TopologyHybridDAG,
			Stages: []verification.VerificationStage{
				{
					ID:       "ROOT-PANIC",
					Category: verification.CategoryStaticFloor,
					Verify: func(ctx context.Context) error {
						panic("dag root panic")
					},
				},
				{
					ID:        "DOWNSTREAM-SKIPPED",
					Category:  verification.CategoryOperationalProof,
					DependsOn: []string{"ROOT-PANIC"},
					Verify: func(ctx context.Context) error {
						t.Error("downstream stage should have been skipped")
						return nil
					},
				},
			},
		}

		report, err := eng.Execute(ctx, org)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Passed {
			t.Fatal("expected DAG report to fail")
		}
		if report.PanicsCaught != 1 {
			t.Fatalf("expected 1 panic caught in DAG, got %d", report.PanicsCaught)
		}
		skipped := report.StageResults["DOWNSTREAM-SKIPPED"]
		if skipped == nil || skipped.Passed || skipped.Error == nil {
			t.Fatalf("expected skipped stage result with error, got %+v", skipped)
		}
	})
}
