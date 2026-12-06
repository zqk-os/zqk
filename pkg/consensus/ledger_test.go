package consensus

import (
	"errors"
	"testing"
	"time"
)

func makeValidEntry(index int64, prevHash string, epoch int64, payload []byte) *LedgerEntry {
	ts := time.Date(2026, 12, 5, 12, 0, int(index), 0, time.UTC)
	hash := CalculateEntryHash(index, prevHash, payload, "peer-agent-1", epoch, ts)
	return &LedgerEntry{
		Index:        index,
		PreviousHash: prevHash,
		Hash:         hash,
		Payload:      payload,
		ProposedBy:   "peer-agent-1",
		Epoch:        epoch,
		Timestamp:    ts,
		Status:       StatusCommitted,
	}
}

func TestLedgerEntry_Validate_Boundaries(t *testing.T) {
	t.Parallel()

	var nilEntry *LedgerEntry
	if err := nilEntry.Validate(); err == nil {
		t.Fatal("expected error for nil entry")
	}

	ts := time.Now().UTC()
	cases := []struct {
		name    string
		entry   *LedgerEntry
		wantErr error
	}{
		{
			name:    "negative index",
			entry:   &LedgerEntry{Index: -1, Hash: "abc", ProposedBy: "a", Timestamp: ts, Status: StatusProposed},
			wantErr: ErrInvalidIndex,
		},
		{
			name:    "non-genesis missing previous hash",
			entry:   &LedgerEntry{Index: 1, Hash: "abc", ProposedBy: "a", Timestamp: ts, Status: StatusProposed},
			wantErr: ErrEmptyPreviousHash,
		},
		{
			name:    "empty hash",
			entry:   &LedgerEntry{Index: 0, ProposedBy: "a", Timestamp: ts, Status: StatusProposed},
			wantErr: ErrEmptyHash,
		},
		{
			name:    "empty proposed_by",
			entry:   &LedgerEntry{Index: 0, Hash: "abc", Timestamp: ts, Status: StatusProposed},
			wantErr: ErrEmptyProposedBy,
		},
		{
			name:    "zero timestamp",
			entry:   &LedgerEntry{Index: 0, Hash: "abc", ProposedBy: "a", Status: StatusProposed},
			wantErr: ErrInvalidTimestamp,
		},
		{
			name:    "invalid status",
			entry:   &LedgerEntry{Index: 0, Hash: "abc", ProposedBy: "a", Timestamp: ts, Status: SettlementStatus("unknown")},
			wantErr: ErrInvalidStatus,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.entry.Validate(); !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestConsensusLedger_AppendChainAndGuards(t *testing.T) {
	t.Parallel()

	l := NewConsensusLedger()
	if l.Head() != nil || l.Len() != 0 || l.CurrentEpoch() != 1 {
		t.Fatalf("unexpected initial ledger state: head=%v len=%d epoch=%d", l.Head(), l.Len(), l.CurrentEpoch())
	}

	// SetEpoch ignores lower/equal epochs and advances on higher epoch
	l.SetEpoch(0)
	if l.CurrentEpoch() != 1 {
		t.Fatalf("expected epoch 1, got %d", l.CurrentEpoch())
	}
	l.SetEpoch(2)
	if l.CurrentEpoch() != 2 {
		t.Fatalf("expected epoch 2, got %d", l.CurrentEpoch())
	}

	// Stale epoch fails closed
	stale := makeValidEntry(0, "", 1, []byte("stale"))
	if err := l.AppendEntry(stale); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("expected ErrStaleEpoch, got %v", err)
	}

	// Non-zero genesis index fails closed
	badGenesis := makeValidEntry(1, "prev", 2, []byte("bad-genesis"))
	if err := l.AppendEntry(badGenesis); err == nil {
		t.Fatal("expected error for non-zero genesis index")
	}

	// Hash mismatch fails closed
	badHash := makeValidEntry(0, "", 2, []byte("genesis"))
	badHash.Hash = "tampered-hash"
	if err := l.AppendEntry(badHash); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}

	// Valid genesis succeeds
	genesis := makeValidEntry(0, "", 2, []byte("genesis"))
	if err := l.AppendEntry(genesis); err != nil {
		t.Fatalf("expected valid genesis to append, got %v", err)
	}
	if l.Len() != 1 || l.Head().Hash != genesis.Hash {
		t.Fatalf("unexpected head after genesis")
	}

	// Duplicate hash fails closed
	if err := l.AppendEntry(genesis); !errors.Is(err, ErrEntryAlreadyExists) {
		t.Fatalf("expected ErrEntryAlreadyExists, got %v", err)
	}

	// Wrong next index fails closed
	wrongIdx := makeValidEntry(2, genesis.Hash, 2, []byte("skip"))
	if err := l.AppendEntry(wrongIdx); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("expected ErrInvalidIndex, got %v", err)
	}

	// Broken chain linkage fails closed
	brokenLink := makeValidEntry(1, "wrong-prev", 2, []byte("broken"))
	if err := l.AppendEntry(brokenLink); !errors.Is(err, ErrChainLinkageBroken) {
		t.Fatalf("expected ErrChainLinkageBroken, got %v", err)
	}

	// Valid next entry with higher epoch advances ledger epoch
	entry1 := makeValidEntry(1, genesis.Hash, 3, []byte("block-1"))
	if err := l.AppendEntry(entry1); err != nil {
		t.Fatalf("expected valid entry1 to append, got %v", err)
	}
	if l.Len() != 2 || l.CurrentEpoch() != 3 || l.Head().Hash != entry1.Hash {
		t.Fatalf("unexpected ledger state after entry1: len=%d epoch=%d", l.Len(), l.CurrentEpoch())
	}
}
