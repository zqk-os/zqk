package consensus

import (
	"context"
	"errors"
	"testing"
)

func TestConsensusNilGuardsAndNilVoteEntry(t *testing.T) {
	var nilLedger *ConsensusLedger
	if err := nilLedger.AppendEntry(&LedgerEntry{}); err == nil {
		t.Fatalf("expected error on nil ConsensusLedger.AppendEntry")
	}

	var nilEngine *SettlementEngine
	nilEngine.Subscribe(nil)
	if err := nilEngine.EmitShockwave(context.Background(), &ShockwaveEvent{EventID: "e1", Source: "s1"}); err == nil {
		t.Fatalf("expected error on nil SettlementEngine.EmitShockwave")
	}
	if _, err := nilEngine.SettleProposal(context.Background(), &SettlementProposal{}); err == nil {
		t.Fatalf("expected error on nil SettlementEngine.SettleProposal")
	}

	engineNoLedger := NewSettlementEngine(nil, 1)
	if _, err := engineNoLedger.SettleProposal(context.Background(), &SettlementProposal{}); err == nil {
		t.Fatalf("expected error on nil ledger in SettleProposal")
	}

	engine := NewSettlementEngine(NewConsensusLedger(), 2)
	// Nil listener must be ignored without panicking on EmitShockwave.
	engine.Subscribe(nil)
	if err := engine.EmitShockwave(context.Background(), &ShockwaveEvent{EventID: "e1", Source: "s1"}); err != nil {
		t.Fatalf("EmitShockwave: %v", err)
	}

	// Nil *QuorumVote inside Votes map must not panic and must count as non-approved.
	_, err := engine.SettleProposal(context.Background(), &SettlementProposal{
		Index:      0,
		ProposedBy: "peer-1",
		Epoch:      1,
		Votes: map[string]*QuorumVote{
			"peer-1": nil,
			"peer-2": {VoterID: "peer-2", Approved: true, Signature: "sig"},
		},
	})
	if !errors.Is(err, ErrQuorumShortfall) {
		t.Fatalf("expected ErrQuorumShortfall with nil vote, got %v", err)
	}
}
