package system

import (
	"context"
	"testing"
)

// GH #3566: seating one launched host must not drop seats other hosts already hold.
func TestEnsureAgentSeatAccountKeepingExisting_PreservesRecordedSeats(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()

	if _, _, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, []string{"claude-code", "cursor-tpm"}, nil); err != nil {
		t.Fatalf("seed seats: %v", err)
	}

	accountID, err := EnsureAgentSeatAccountKeepingExisting(ctx, tmp, sp, "oss-ollama", nil)
	if err != nil {
		t.Fatalf("EnsureAgentSeatAccountKeepingExisting: %v", err)
	}
	if accountID != "ACC-AGENT-OSS-OLLAMA" {
		t.Fatalf("accountID = %q, want ACC-AGENT-OSS-OLLAMA", accountID)
	}
	if _, err := sp.Read(ctx, nil, accountID); err != nil {
		t.Fatalf("seat account was not created: %v", err)
	}

	state, err := loadAgentSeatsState(tmp)
	if err != nil {
		t.Fatalf("load seats state: %v", err)
	}
	got := map[string]bool{}
	for _, binding := range state.Seats {
		got[binding.SeatName] = true
	}
	for _, want := range []string{"claude-code", "cursor-tpm", "oss-ollama"} {
		if !got[want] {
			t.Fatalf("agent_seats.json lost seat %q: %+v", want, state.Seats)
		}
	}

	again, err := EnsureAgentSeatAccountKeepingExisting(ctx, tmp, sp, "oss-ollama", nil)
	if err != nil || again != accountID {
		t.Fatalf("re-seat = (%q, %v), want idempotent %q", again, err, accountID)
	}
	if state, err = loadAgentSeatsState(tmp); err != nil || len(state.Seats) != 3 {
		t.Fatalf("re-seat duplicated or dropped seats: %+v (err=%v)", state.Seats, err)
	}
}

func TestEnsureAgentSeatAccountKeepingExisting_RejectsEmptySeat(t *testing.T) {
	if _, err := EnsureAgentSeatAccountKeepingExisting(context.Background(), t.TempDir(), newMemIdentityStorage(), "  ", nil); err == nil {
		t.Fatal("expected an error for an empty seat")
	}
}
