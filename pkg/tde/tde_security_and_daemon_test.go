package tde

import (
	"context"
	"testing"
	"time"
)

type nilResultEvaluator struct{}

func (nilResultEvaluator) Evaluate(context.Context, *Envelope) (*EvaluationResult, error) {
	return nil, nil
}

func TestHighRiskGovernance_CaseAndWhitespaceBypassClosed(t *testing.T) {
	t.Parallel()

	eval := &HighRiskPolicyEvaluator{}
	cases := []Envelope{
		{ID: "e1", Kind: "Policy", TargetID: "NORMAL-1"},
		{ID: "e2", Kind: "  KEYSTORE  ", TargetID: "NORMAL-2"},
		{ID: "e3", Kind: "ReQuIrEmEnT", TargetID: "NORMAL-3"},
		{ID: "e4", Kind: "REPUTATION", TargetID: "NORMAL-4"},
		{ID: "e5", Kind: "task", TargetID: "pol-123"},
		{ID: "e6", Kind: "task", TargetID: "  req-456  "},
		{ID: "e7", Kind: "task", TargetID: "goal-789"},
		{ID: "e8", Kind: "task", TargetID: "key-abc"},
		{ID: "e9", Kind: "task", TargetID: "rep-xyz"},
	}

	for _, env := range cases {
		res, err := eval.Evaluate(context.Background(), &env)
		if err != nil {
			t.Fatalf("Evaluate(%+v) error: %v", env, err)
		}
		if res.Status != GovernanceBlocked {
			t.Errorf("Evaluate(%+v) = %q, want %q", env, res.Status, GovernanceBlocked)
		}
	}
}

func TestSkillSigningEvaluator_CaseAndWhitespaceBypassClosed(t *testing.T) {
	t.Parallel()

	eval := &SkillSigningEvaluator{}
	cases := []Envelope{
		{ID: "s1", Kind: "AGENT_SKILL", Signature: "", MerkleProof: "proof"},
		{ID: "s2", Kind: "  Agent_Skill  ", Signature: "   ", MerkleProof: "proof"},
		{ID: "s3", Kind: "SCRIPT", Signature: "sig", MerkleProof: "   "},
		{ID: "s4", Kind: " script ", Signature: "\t\n", MerkleProof: "\t"},
	}

	for _, env := range cases {
		res, err := eval.Evaluate(context.Background(), &env)
		if err != nil {
			t.Fatalf("Evaluate(%+v) error: %v", env, err)
		}
		if res.Status != GovernanceBlocked {
			t.Errorf("Evaluate(%+v) = %q, want %q", env, res.Status, GovernanceBlocked)
		}
	}
}

func TestGovernanceEngineAndEnforcer_NilGuards(t *testing.T) {
	t.Parallel()

	var nilEngine *GovernanceEngine
	if _, err := nilEngine.Review(context.Background(), &Envelope{ID: "e1"}); err == nil {
		t.Fatal("expected error from nil GovernanceEngine.Review")
	}

	var nilEnforcer *TransportEnforcer
	if _, err := nilEnforcer.EvaluateTransport(context.Background(), &Envelope{ID: "e1"}); err == nil {
		t.Fatal("expected error from nil TransportEnforcer.EvaluateTransport")
	}

	engWithNil := NewGovernanceEngine([]CognitiveEvaluator{nil, &FastPathEvaluator{}})
	res, err := engWithNil.Review(context.Background(), &Envelope{ID: "e2", Kind: "task"})
	if err != nil || res.Status != GovernanceApproved {
		t.Fatalf("expected nil evaluator to be skipped safely, got res=%+v err=%v", res, err)
	}

	engNilRes := NewGovernanceEngine([]CognitiveEvaluator{nilResultEvaluator{}})
	if _, err := engNilRes.Review(context.Background(), &Envelope{ID: "e3"}); err == nil {
		t.Fatal("expected fail-closed error when evaluator returns nil result")
	}
}

func TestDaemon_IdempotentStopNonPositiveIntervalAndNilGuards(t *testing.T) {
	t.Parallel()

	var nilDaemon *Daemon
	nilDaemon.Start()
	nilDaemon.Stop()
	if err := nilDaemon.ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error from nil Daemon.ProcessExpired")
	}

	wal, err := NewStagingWAL(t.TempDir())
	if err != nil {
		t.Fatalf("NewStagingWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	if err := NewDaemon(t.TempDir(), nil, &mockMutator{}, 0).ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error when staging WAL is nil")
	}
	if err := NewDaemon(t.TempDir(), wal, nil, 0).ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error when mutator is nil")
	}

	// Non-positive interval must not panic in time.NewTicker, and repeated Stop must be idempotent.
	d := NewDaemon(t.TempDir(), wal, &mockMutator{applied: map[string]bool{}}, 0)
	d.Start()
	startTick := time.NewTicker(time.Millisecond)
	defer startTick.Stop()
	startDeadline := time.NewTimer(2 * time.Second)
	defer startDeadline.Stop()
	for !d.started.Load() {
		select {
		case <-startTick.C:
		case <-startDeadline.C:
			d.Stop()
			t.Fatal("timed out waiting for TDE daemon loop to start")
		}
	}
	d.Stop()
	d.Stop()
}

func TestRegisterAction_NilHandlerUnregistersWithoutPanic(t *testing.T) {
	op := "tde-nil-handler-test-op"
	RegisterAction(op, func(context.Context, Envelope) error { return nil })
	RegisterAction(op, nil)

	if err := ExecuteAction(context.Background(), Envelope{Operation: op}); err == nil {
		t.Fatal("expected error after unregistering nil handler")
	}
}
