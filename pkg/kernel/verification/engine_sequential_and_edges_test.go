package verification

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEngine_ValidateOrganizer_Nil(t *testing.T) {
	eng := NewEngine()
	if err := eng.ValidateOrganizer(nil); !errors.Is(err, ErrNilOrganizer) {
		t.Fatalf("expected ErrNilOrganizer, got %v", err)
	}
	if _, err := eng.Execute(context.Background(), nil); !errors.Is(err, ErrNilOrganizer) {
		t.Fatalf("expected ErrNilOrganizer from Execute(nil), got %v", err)
	}
}

func TestEngine_Execute_SequentialPassFailPanicAndDefault(t *testing.T) {
	eng := NewEngine()

	t.Run("sequential all pass with nil Verify and custom timeout", func(t *testing.T) {
		var order []string
		org := &ExecutionOrganizer{
			TestCaseID: "TST-SEQ-PASS",
			Mode:       TopologySequential,
			Stages: []VerificationStage{
				{
					ID:      "S1",
					Timeout: 2 * time.Second,
					Verify: func(ctx context.Context) error {
						order = append(order, "S1")
						return nil
					},
				},
				{
					ID:     "S2",
					Verify: nil, // vacuous pass
				},
			},
		}
		rep, err := eng.Execute(context.Background(), org)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if !rep.Passed || len(rep.StageResults) != 2 || !rep.StageResults["S2"].Passed {
			t.Fatalf("unexpected report: %+v", rep)
		}
		if len(order) != 1 || order[0] != "S1" {
			t.Fatalf("unexpected order: %v", order)
		}
	})

	t.Run("sequential stops on first failure", func(t *testing.T) {
		secondRan := false
		org := &ExecutionOrganizer{
			TestCaseID: "TST-SEQ-FAIL",
			Mode:       TopologySequential,
			Stages: []VerificationStage{
				{
					ID: "S1",
					Verify: func(ctx context.Context) error {
						return errors.New("boom")
					},
				},
				{
					ID: "S2",
					Verify: func(ctx context.Context) error {
						secondRan = true
						return nil
					},
				},
			},
		}
		rep, err := eng.Execute(context.Background(), org)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if rep.Passed || secondRan {
			t.Fatalf("expected failure and stop before S2: passed=%v secondRan=%v", rep.Passed, secondRan)
		}
	})

	t.Run("sequential catches panic and defaults unknown mode to sequential", func(t *testing.T) {
		org := &ExecutionOrganizer{
			TestCaseID: "TST-SEQ-PANIC",
			Mode:       TopologyMode("unknown-mode"),
			Stages: []VerificationStage{
				{
					ID: "S1",
					Verify: func(ctx context.Context) error {
						panic("unexpected stage crash")
					},
				},
				{
					ID:     "S2",
					Verify: func(ctx context.Context) error { return nil },
				},
			},
		}
		rep, err := eng.Execute(context.Background(), org)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if rep.Passed || rep.PanicsCaught != 1 || !rep.StageResults["S1"].Panicked {
			t.Fatalf("expected 1 caught panic, got %+v", rep)
		}
	})
}

func TestEngine_Execute_HybridDAG_UpstreamPanicSkipsDependent(t *testing.T) {
	eng := NewEngine()
	org := &ExecutionOrganizer{
		TestCaseID: "TST-DAG-PANIC",
		Mode:       TopologyHybridDAG,
		Stages: []VerificationStage{
			{
				ID: "A",
				Verify: func(ctx context.Context) error {
					panic("dag boom")
				},
			},
			{
				ID:        "B",
				DependsOn: []string{"A"},
				Verify:    func(ctx context.Context) error { return nil },
			},
		},
	}
	rep, err := eng.Execute(context.Background(), org)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if rep.Passed || rep.PanicsCaught != 1 {
		t.Fatalf("expected failed report with 1 panic, got %+v", rep)
	}
	if rep.StageResults["B"] == nil || rep.StageResults["B"].Passed || rep.StageResults["B"].Error == nil {
		t.Fatalf("expected dependent stage B to be marked skipped/failed, got %+v", rep.StageResults["B"])
	}
}
