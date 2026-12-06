package tde

import (
	"context"
	"testing"
	"time"
)

type nilResultEvaluator struct{}

func (nilResultEvaluator) Evaluate(_ context.Context, _ *Envelope) (*EvaluationResult, error) {
	return nil, nil
}

func TestGovernance_BlocksCaseAndWhitespaceBypassAndNilGuards(t *testing.T) {
	highRiskEval := &HighRiskPolicyEvaluator{}
	for _, env := range []Envelope{
		{Kind: "POLICY", TargetID: "OBJ-1"},
		{Kind: "  Policy  ", TargetID: "OBJ-2"},
		{Kind: "KeyStore", TargetID: "OBJ-3"},
		{Kind: "backlog_item", TargetID: "pol-123"},
		{Kind: "backlog_item", TargetID: "  REQ-456 "},
		{Kind: "backlog_item", TargetID: "key-789"},
	} {
		res, err := highRiskEval.Evaluate(context.Background(), &env)
		if err != nil {
			t.Fatalf("Evaluate(%+v) error: %v", env, err)
		}
		if res.Status != GovernanceBlocked {
			t.Fatalf("expected high-risk envelope %+v to be blocked, got %s", env, res.Status)
		}
	}

	skillEval := &SkillSigningEvaluator{}
	for _, env := range []Envelope{
		{Kind: "Script", TargetID: "s1", Signature: "   ", MerkleProof: "proof"},
		{Kind: " AGENT_SKILL ", TargetID: "s2", Signature: "sig", MerkleProof: "\t "},
	} {
		res, err := skillEval.Evaluate(context.Background(), &env)
		if err != nil {
			t.Fatalf("SkillSigningEvaluator(%+v) error: %v", env, err)
		}
		if res.Status != GovernanceBlocked {
			t.Fatalf("expected unsigned/whitespace skill %+v to be blocked, got %s", env, res.Status)
		}
	}

	// Nil receiver, nil evaluator entry, nil EvaluationResult, cancelled ctx.
	var nilEngine *GovernanceEngine
	if _, err := nilEngine.Review(context.Background(), &Envelope{}); err == nil {
		t.Fatal("expected error from nil GovernanceEngine")
	}
	var nilEnforcer *TransportEnforcer
	if _, err := nilEnforcer.EvaluateTransport(context.Background(), &Envelope{}); err == nil {
		t.Fatal("expected error from nil TransportEnforcer")
	}
	eng := NewGovernanceEngine([]CognitiveEvaluator{nil, nilResultEvaluator{}})
	if _, err := eng.Review(context.Background(), &Envelope{}); err == nil {
		t.Fatal("expected error when evaluator returns nil result")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewGovernanceEngine(nil).Review(ctx, &Envelope{}); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}

func TestDaemonAndWAL_LifecycleAndNilGuards(t *testing.T) {
	// Non-positive interval, double Start, and double Stop must never panic.
	d := NewDaemon(t.TempDir(), nil, nil, 0)
	d.Start()
	d.Start()
	d.Stop()
	d.Stop()

	// Stop before Start must not deadlock.
	d2 := NewDaemon(t.TempDir(), nil, nil, -time.Second)
	d2.Stop()

	// Nil daemon / missing mutator / missing WAL must fail closed.
	var nilDaemon *Daemon
	nilDaemon.Start()
	nilDaemon.Stop()
	if err := nilDaemon.ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error on nil Daemon.ProcessExpired")
	}
	if err := d.ProcessExpired(context.Background()); err == nil {
		t.Fatal("expected error on Daemon with nil mutator/WAL")
	}

	// Nil StagingWAL must fail closed without panicking.
	var nilWAL *StagingWAL
	if err := nilWAL.Stage(Envelope{ID: "e1"}); err == nil {
		t.Fatal("expected error on nil WAL.Stage")
	}
	if err := nilWAL.Revoke("e1"); err == nil {
		t.Fatal("expected error on nil WAL.Revoke")
	}
	if err := nilWAL.MarkCommitted("e1"); err == nil {
		t.Fatal("expected error on nil WAL.MarkCommitted")
	}
	if err := nilWAL.Sync(); err == nil {
		t.Fatal("expected error on nil WAL.Sync")
	}
	if err := nilWAL.Close(); err != nil {
		t.Fatalf("expected nil on nil WAL.Close, got %v", err)
	}
}
