package consensus

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestSettlementEngine_NilVoteLedgerSubscriberAndCanceledCtx(t *testing.T) {
	t.Parallel()

	// Nil subscriber must not panic when EmitShockwave runs.
	ledger := NewConsensusLedger()
	engine := NewSettlementEngine(ledger, 3)
	engine.Subscribe(nil)
	called := false
	engine.Subscribe(func(*ShockwaveEvent) { called = true })

	if err := engine.EmitShockwave(context.Background(), &ShockwaveEvent{
		EventID:   "ev-1",
		Source:    "node-1",
		Epoch:     1,
		Kind:      "test",
		EmittedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("EmitShockwave: %v", err)
	}
	if !called {
		t.Fatal("expected non-nil subscriber to be invoked")
	}

	// Canceled context fails closed before mutating state or notifying subscribers.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	called = false
	if err := engine.EmitShockwave(canceledCtx, &ShockwaveEvent{
		EventID: "ev-2",
		Source:  "node-1",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from EmitShockwave, got %v", err)
	}
	if called {
		t.Fatal("subscriber should not be invoked when context is canceled")
	}

	// Nil QuorumVote entry inside Votes must not panic; valid quorum still settles.
	prop := &SettlementProposal{
		Index:      0,
		Payload:    []byte("genesis-payload"),
		ProposedBy: "node-1",
		Epoch:      1,
		Votes: map[string]*QuorumVote{
			"node-nil": nil,
			"node-1":   {VoterID: "node-1", Approved: true, Signature: "sig-1"},
			"node-2":   {VoterID: "node-2", Approved: true, Signature: "sig-2"},
		},
	}
	if _, err := engine.SettleProposal(canceledCtx, prop); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from SettleProposal, got %v", err)
	}
	entry, err := engine.SettleProposal(context.Background(), prop)
	if err != nil {
		t.Fatalf("SettleProposal with nil vote entry failed: %v", err)
	}
	if len(entry.Signatures) != 2 {
		t.Fatalf("expected 2 signatures, got %d", len(entry.Signatures))
	}

	// Nil ledger fails closed with error instead of panicking.
	nilLedgerEngine := NewSettlementEngine(nil, 1)
	if _, err := nilLedgerEngine.SettleProposal(context.Background(), prop); err == nil {
		t.Fatal("expected error for nil ledger, got nil")
	}
}

func TestConsensusLedger_ClonesEntryPayloadAndSignatures(t *testing.T) {
	t.Parallel()

	ledger := NewConsensusLedger()
	payload := []byte("immutable-payload")
	entry := makeValidEntry(0, "", 1, payload)
	entry.Signatures = map[string]string{"v1": "sig1"}

	if err := ledger.AppendEntry(entry); err != nil {
		t.Fatalf("AppendEntry: %v", err)
	}

	// Mutating caller's entry after AppendEntry must not alter ledger state.
	entry.Payload[0] = 'X'
	entry.Signatures["v1"] = "tampered"

	head := ledger.Head()
	if !bytes.Equal(head.Payload, []byte("immutable-payload")) {
		t.Fatalf("ledger payload mutated via caller slice: got %q", head.Payload)
	}
	if head.Signatures["v1"] != "sig1" {
		t.Fatalf("ledger signatures mutated via caller map: got %q", head.Signatures["v1"])
	}

	// Mutating the Head() snapshot must not alter subsequent Head() reads.
	head.Payload[0] = 'Y'
	head.Signatures["v1"] = "tampered2"
	head2 := ledger.Head()
	if !bytes.Equal(head2.Payload, []byte("immutable-payload")) {
		t.Fatalf("ledger payload mutated via Head() snapshot: got %q", head2.Payload)
	}
	if head2.Signatures["v1"] != "sig1" {
		t.Fatalf("ledger signatures mutated via Head() snapshot: got %q", head2.Signatures["v1"])
	}
}
