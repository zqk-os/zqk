package verification

import (
	"context"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestEngine_NilReceiverNilCtxAndCancelledCtx(t *testing.T) {
	var nilEng *Engine
	if err := nilEng.ValidateOrganizer(&ExecutionOrganizer{}); err == nil {
		t.Fatal("expected error from nil Engine.ValidateOrganizer")
	}
	if _, err := nilEng.Execute(context.Background(), &ExecutionOrganizer{}); err == nil {
		t.Fatal("expected error from nil Engine.Execute")
	}

	eng := NewEngine()
	org := &ExecutionOrganizer{
		TestCaseID: "TST-1",
		Mode:       TopologyHybridDAG,
		Stages: []VerificationStage{
			{ID: "s2"},
			{ID: "s1"},
		},
	}

	// Nil context must default safely instead of panicking.
	rep, err := eng.Execute(nilContext, org)
	if err != nil || !rep.Passed {
		t.Fatalf("expected nil ctx Execute to succeed, got rep=%+v err=%v", rep, err)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.Execute(cancelCtx, org); err == nil {
		t.Fatal("expected error for cancelled ctx in Execute")
	}
}
