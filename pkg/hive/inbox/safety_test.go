package inbox

import (
	"bytes"
	"errors"
	"testing"
)

func TestMemoryInbox_CloningBlankIDAndDeterministicOrder(t *testing.T) {
	in := NewMemoryInbox()

	if err := in.Submit(TDEEnvelope{ID: "   "}); err == nil {
		t.Fatal("expected error for blank envelope ID")
	}

	caps := []string{"cap-1"}
	payload := []byte("original-payload")
	if err := in.Submit(TDEEnvelope{ID: "env-b", CapabilityRefs: caps, Payload: payload}); err != nil {
		t.Fatalf("Submit env-b: %v", err)
	}
	if err := in.Submit(TDEEnvelope{ID: "env-a", CapabilityRefs: []string{"cap-2"}, Payload: []byte("a")}); err != nil {
		t.Fatalf("Submit env-a: %v", err)
	}

	// Mutating caller slices after Submit must not affect stored state.
	caps[0] = "tampered-cap"
	payload[0] = 'X'

	got, err := in.Get("env-b")
	if err != nil {
		t.Fatalf("Get env-b: %v", err)
	}
	if got.CapabilityRefs[0] != "cap-1" || string(got.Payload) != "original-payload" {
		t.Fatalf("caller mutation leaked into inbox: %+v", got)
	}

	// Mutating returned slices must not affect stored state.
	got.CapabilityRefs[0] = "mutated-get"
	got.Payload[0] = 'Z'
	got2, err := in.Get("env-b")
	if err != nil {
		t.Fatalf("second Get env-b: %v", err)
	}
	if got2.CapabilityRefs[0] != "cap-1" || string(got2.Payload) != "original-payload" {
		t.Fatalf("returned slice mutation leaked into inbox: %+v", got2)
	}

	pending := in.ListPending()
	if len(pending) != 2 || pending[0].ID != "env-a" || pending[1].ID != "env-b" {
		t.Fatalf("expected deterministic sorted order [env-a, env-b], got %+v", pending)
	}
}

func TestPersistentInbox_LargePayloadReplayAndClosedGuards(t *testing.T) {
	if _, err := NewPersistentInbox("   "); err == nil {
		t.Fatal("expected error for blank stateDir")
	}

	dir := t.TempDir()
	pi, err := NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("NewPersistentInbox: %v", err)
	}

	// > 64 KiB payload exceeds default bufio.Scanner limit.
	largePayload := bytes.Repeat([]byte("A"), 128*1024)
	if err := pi.Submit(TDEEnvelope{ID: "env-large", Payload: largePayload}); err != nil {
		t.Fatalf("Submit large payload: %v", err)
	}
	if err := pi.Approve("env-large"); err != nil {
		t.Fatalf("Approve large payload: %v", err)
	}
	if err := pi.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent second Close.
	if err := pi.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// Post-close operations fail closed with ErrInboxClosed.
	if err := pi.Submit(TDEEnvelope{ID: "after-close"}); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on Submit after Close, got %v", err)
	}
	if err := pi.Approve("env-large"); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on Approve after Close, got %v", err)
	}
	if err := pi.Reject("env-large", "r"); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on Reject after Close, got %v", err)
	}

	// Replay from disk must recover the >64 KiB envelope and its approved status.
	replayed, err := NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("replay NewPersistentInbox: %v", err)
	}
	defer func() { _ = replayed.Close() }()

	got, err := replayed.Get("env-large")
	if err != nil {
		t.Fatalf("replayed Get: %v", err)
	}
	if got.Status != StatusApproved || len(got.Payload) != len(largePayload) {
		t.Fatalf("unexpected replayed envelope: status=%s payloadLen=%d", got.Status, len(got.Payload))
	}

	// Nil receiver guards must not panic.
	var nilPI *PersistentInbox
	if err := nilPI.Submit(TDEEnvelope{ID: "x"}); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on nil Submit, got %v", err)
	}
	if _, err := nilPI.Get("x"); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on nil Get, got %v", err)
	}
	if nilPI.ListPending() != nil {
		t.Fatal("expected nil ListPending on nil receiver")
	}
	if err := nilPI.Close(); err != nil {
		t.Fatalf("expected nil Close on nil receiver, got %v", err)
	}

	var nilSI *StorageInbox
	if err := nilSI.Submit(TDEEnvelope{ID: "x"}); err == nil {
		t.Fatal("expected error on nil StorageInbox.Submit")
	}
	if _, err := nilSI.Get("x"); !errors.Is(err, ErrEnvelopeNotFound) {
		t.Fatalf("expected ErrEnvelopeNotFound on nil StorageInbox.Get, got %v", err)
	}
	if nilSI.ListPending() != nil {
		t.Fatal("expected nil on nil StorageInbox.ListPending")
	}
	if err := nilSI.Approve("x"); err == nil {
		t.Fatal("expected error on nil StorageInbox.Approve")
	}
}
