package agentfeed

import (
	"strings"
	"testing"
)

func TestVendorPathPolicy_EdgePaths(t *testing.T) {
	orig := CurrentVendorPathPolicy()
	t.Cleanup(func() { SetVendorPathPolicy(orig) })

	// Empty policy falls back to DefaultVendorBrainMarkers.
	SetVendorPathPolicy(VendorPathPolicy{})
	cur := CurrentVendorPathPolicy()
	if len(cur.ForbiddenMarkers) != len(DefaultVendorBrainMarkers) {
		t.Fatalf("expected default markers, got %v", cur.ForbiddenMarkers)
	}

	// FindLeak ignores blank inputs and blank markers.
	custom := VendorPathPolicy{ForbiddenMarkers: []string{"", "   ", ".custombrain"}}
	if _, ok := custom.FindLeak("   "); ok {
		t.Fatal("blank input must not report leak")
	}
	if m, ok := custom.FindLeak("/tmp/.custombrain/feed.jsonl"); !ok || m != ".custombrain" {
		t.Fatalf("expected .custombrain leak, got %q %v", m, ok)
	}

	// LeakIssues reports all 3 slots when contaminated.
	issues := custom.LeakIssues("/root/.custombrain", "/feed/.custombrain/log", "policy .custombrain")
	if len(issues) != 3 {
		t.Fatalf("expected 3 leak issues, got %v", issues)
	}
}

func TestWakeAdapterAndPasteStub_EdgePaths(t *testing.T) {
	orig := CurrentPeerWakeAdapter()
	t.Cleanup(func() { SetPeerWakeAdapter(orig) })

	SetPeerWakeAdapter(nil)
	if CurrentPeerWakeAdapter() == nil {
		t.Fatal("expected non-nil default wake adapter after SetPeerWakeAdapter(nil)")
	}
	if SeatKindForAgent("  ") != SeatKindWorker {
		t.Fatal("blank agent must resolve to SeatKindWorker")
	}
	if SeatKindForAgentIn("", "  ") != SeatKindWorker {
		t.Fatal("blank agent in SeatKindForAgentIn must resolve to SeatKindWorker")
	}

	// PeerAckPasteStub empty vs non-empty eventID.
	emptyStub := PeerAckPasteStub("   ")
	if !strings.Contains(emptyStub, "peer_ack received") {
		t.Fatalf("unexpected empty PeerAckPasteStub: %q", emptyStub)
	}
	idStub := PeerAckPasteStub("EVT-123")
	if !strings.Contains(idStub, "EVT-123") {
		t.Fatalf("unexpected eventID PeerAckPasteStub: %q", idStub)
	}

	// commsCheckWakeStub coordinator role prefix.
	stub, ok := commsCheckWakeStub("", WakePasteRoleCoordinator, "EVT-9", "coord-1", "COMMS-CHECK CC-999 ping")
	if !ok || !strings.Contains(stub, attnPrefixCoordinator) || !strings.Contains(stub, "CC-999") {
		t.Fatalf("unexpected coordinator commsCheckWakeStub: ok=%v stub=%q", ok, stub)
	}

	// NamedATKID and ParseCommsCheckChallenge edge branches.
	if NamedATKID("   ") != "" {
		t.Fatal("blank NamedATKID must return empty")
	}
	if _, ok := ParseCommsCheckChallenge("COMMS-CHECK BAD-NONCE"); ok {
		t.Fatal("non-CC nonce must fail ParseCommsCheckChallenge")
	}
}
