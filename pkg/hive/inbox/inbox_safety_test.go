package inbox

import (
	"bytes"
	"testing"
)

func TestInbox_DefensiveCloneDeterministicOrderAndLargeWALReplay(t *testing.T) {
	mem := NewMemoryInbox()
	origPayload := []byte("hello")
	origRefs := []string{"cap-a"}
	if err := mem.Submit(TDEEnvelope{ID: "env-2", CapabilityRefs: origRefs, Payload: origPayload}); err != nil {
		t.Fatalf("Submit env-2 failed: %v", err)
	}
	if err := mem.Submit(TDEEnvelope{ID: "env-1", CapabilityRefs: []string{"cap-b"}, Payload: []byte("world")}); err != nil {
		t.Fatalf("Submit env-1 failed: %v", err)
	}

	// Mutating caller slices must not corrupt stored envelope.
	origPayload[0] = 'X'
	origRefs[0] = "mutated"
	got, err := mem.Get("env-2")
	if err != nil {
		t.Fatalf("Get env-2 failed: %v", err)
	}
	if string(got.Payload) != "hello" || got.CapabilityRefs[0] != "cap-a" {
		t.Fatalf("expected defensive clone on Submit, got payload=%q refs=%v", string(got.Payload), got.CapabilityRefs)
	}
	got.Payload[0] = 'Y'
	got2, _ := mem.Get("env-2")
	if string(got2.Payload) != "hello" {
		t.Fatalf("expected defensive clone on Get, got %q", string(got2.Payload))
	}

	pending := mem.ListPending()
	if len(pending) != 2 || pending[0].ID != "env-1" || pending[1].ID != "env-2" {
		t.Fatalf("expected sorted pending [env-1 env-2], got %+v", pending)
	}

	// PersistentInbox blank stateDir and >64 KiB payload replay.
	if _, err := NewPersistentInbox("   "); err == nil {
		t.Fatal("expected error for blank stateDir")
	}
	var nilPI *PersistentInbox
	if err := nilPI.Submit(TDEEnvelope{ID: "x"}); err == nil {
		t.Fatal("expected error from nil PersistentInbox.Submit")
	}
	if _, err := nilPI.Get("x"); err == nil {
		t.Fatal("expected error from nil PersistentInbox.Get")
	}
	if nilPI.ListPending() != nil {
		t.Fatal("expected nil from nil PersistentInbox.ListPending")
	}
	if err := nilPI.Approve("x"); err == nil {
		t.Fatal("expected error from nil PersistentInbox.Approve")
	}

	dir := t.TempDir()
	pi, err := NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("NewPersistentInbox failed: %v", err)
	}
	largePayload := bytes.Repeat([]byte("A"), 90*1024) // > 64 KiB default bufio.Scanner limit
	if err := pi.Submit(TDEEnvelope{ID: "env-large", Payload: largePayload}); err != nil {
		t.Fatalf("Submit large failed: %v", err)
	}
	_ = pi.Close()

	reopened, err := NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("reopen NewPersistentInbox failed: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	replayed, err := reopened.Get("env-large")
	if err != nil {
		t.Fatalf("expected >64KiB envelope to replay cleanly, got err=%v", err)
	}
	if !bytes.Equal(replayed.Payload, largePayload) {
		t.Fatalf("replayed payload length mismatch: got %d want %d", len(replayed.Payload), len(largePayload))
	}
}
