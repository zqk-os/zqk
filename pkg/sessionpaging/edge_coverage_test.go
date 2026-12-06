package sessionpaging

import (
	"errors"
	"testing"
)

func TestColdStore_NilAndValidationGuards(t *testing.T) {
	t.Parallel()

	if _, err := NewColdStore("   "); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot, got %v", err)
	}

	var nilCold *ColdStore
	if err := nilCold.Put("s1", "ep1", []byte("x")); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot on nil Put, got %v", err)
	}
	if _, err := nilCold.Recall("s1", "ep1"); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot on nil Recall, got %v", err)
	}

	cold, err := NewColdStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := cold.Put("", "ep1", []byte("x")); !errors.Is(err, ErrEmptySessionID) {
		t.Fatalf("expected ErrEmptySessionID, got %v", err)
	}
	if err := cold.Put("s1", "", []byte("x")); !errors.Is(err, ErrEmptyEpisodeID) {
		t.Fatalf("expected ErrEmptyEpisodeID, got %v", err)
	}
	for _, badID := range []string{"a/b", `a\b`, ".", "..", "has space"} {
		if err := cold.Put("s1", badID, []byte("x")); !errors.Is(err, ErrInvalidEpisodeID) {
			t.Fatalf("expected ErrInvalidEpisodeID for %q, got %v", badID, err)
		}
		if _, err := cold.Recall("s1", badID); !errors.Is(err, ErrInvalidEpisodeID) {
			t.Fatalf("expected ErrInvalidEpisodeID on Recall for %q, got %v", badID, err)
		}
	}

	if _, err := cold.Recall("s1", "missing-ep"); !errors.Is(err, ErrEpisodeNotFound) {
		t.Fatalf("expected ErrEpisodeNotFound, got %v", err)
	}

	if _, err := EvictHotToCold(nil, cold, "s1", "p1"); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot for nil hot store, got %v", err)
	}
	hot, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EvictHotToCold(hot, nil, "s1", "p1"); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot for nil cold store, got %v", err)
	}
	if _, err := EvictHotToCold(hot, cold, "s1", "does-not-exist"); err == nil {
		t.Fatal("expected error evicting nonexistent hot page")
	}
}

func TestHotStore_NilAndOptionGuards(t *testing.T) {
	t.Parallel()

	var nilStore *Store
	if err := nilStore.Put("s1", "p1", []byte("x")); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot on nil Put, got %v", err)
	}
	if _, err := nilStore.Get("s1", "p1"); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot on nil Get, got %v", err)
	}
	if _, err := nilStore.ListPageIDs("s1"); !errors.Is(err, ErrEmptyProjectRoot) {
		t.Fatalf("expected ErrEmptyProjectRoot on nil ListPageIDs, got %v", err)
	}

	hot, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hot = hot.WithMaxHotPages(-5)
	if _, err := hot.ListPageIDs("   "); !errors.Is(err, ErrEmptySessionID) {
		t.Fatalf("expected ErrEmptySessionID, got %v", err)
	}
	if err := hot.Put("s1", "bad page", []byte("x")); !errors.Is(err, ErrInvalidPageID) {
		t.Fatalf("expected ErrInvalidPageID, got %v", err)
	}
	if _, err := hot.Get("s1", "../escape"); !errors.Is(err, ErrInvalidPageID) {
		t.Fatalf("expected ErrInvalidPageID on Get, got %v", err)
	}

	// sanitizeSegment fallback on empty/punctuation-only segment
	if got := sanitizeSegment("///"); got == "" {
		t.Fatal("expected non-empty fallback segment")
	}
}

func TestHandoffPacket_NilAndBudgetEdgeCases(t *testing.T) {
	t.Parallel()

	if got := EstimateHandoffTokens(""); got != 0 {
		t.Fatalf("expected 0 tokens for empty text, got %d", got)
	}
	if got := EstimateHandoffTokens("hello world"); got == 0 {
		t.Fatal("expected positive token count for non-empty text")
	}
	if _, err := MarshalHandoffPacketJSON(nil); err == nil {
		t.Fatal("expected error marshaling nil packet")
	}

	var nilPkt *HandoffPacket
	if err := nilPkt.Validate(); err == nil {
		t.Fatal("expected error validating nil packet")
	}

	empty := &HandoffPacket{}
	if err := empty.Validate(); err == nil {
		t.Fatal("expected error validating empty packet")
	}

	// Budget truncation with long fields
	pkt := &HandoffPacket{
		Schema:        HandoffSchemaVersion,
		GeneratedAt:   "2026-12-05T12:00:00Z",
		ProjectRoot:   "/tmp/demo",
		ModifiedFiles: []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"},
		DiffStat:      "lots of diff lines\nline 2\nline 3\nline 4\nline 5",
		Note:          "very long handoff note that should be truncated when max tokens is tiny",
		ActiveGoals: []HandoffObjectRef{
			{ID: "GOAL-1", Kind: "goal", Title: "Goal One", Status: "active"},
		},
		ResumeCommands: []string{"zqk workflow whats-next"},
		MaxTokens:      20,
	}
	enforceHandoffTokenBudget(pkt)
	if !pkt.Truncated {
		t.Fatalf("expected packet to be marked Truncated under tight 20-token budget")
	}
}
