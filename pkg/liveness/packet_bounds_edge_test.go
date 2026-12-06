package liveness

import (
	"strings"
	"testing"
)

func TestPulsePacket_DefaultCadenceEncodeAndDecodeBounds(t *testing.T) {
	// Non-positive cadence defaults to DefaultCadenceMS.
	p := NewPulsePacket("  holon-1  ", 42, 0, "  running  ")
	if p.CadenceMS != DefaultCadenceMS {
		t.Fatalf("expected DefaultCadenceMS=%d, got %d", DefaultCadenceMS, p.CadenceMS)
	}
	if p.HolonID != "holon-1" || p.Phase != "running" {
		t.Fatalf("expected trimmed fields, got %+v", p)
	}

	// Validate negative timestamp.
	badTS := *p
	badTS.Timestamp = 0
	if err := badTS.Validate(); err == nil {
		t.Fatal("expected error for zero timestamp")
	}

	// Encode rejects invalid packet.
	if _, err := badTS.Encode(); err == nil {
		t.Fatal("expected Encode error for invalid packet")
	}

	// Encode rejects oversized packet.
	huge := NewPulsePacket("holon-huge", 42, DefaultCadenceMS, "running")
	huge.Metadata["blob"] = strings.Repeat("x", MaxPulsePacketBytes+64)
	if _, err := huge.Encode(); err == nil {
		t.Fatal("expected Encode error for oversized packet")
	}

	// DecodePulsePacket edge errors: empty, oversized, bad JSON, invalid fields.
	if _, err := DecodePulsePacket(nil); err == nil {
		t.Fatal("expected error for empty payload")
	}
	if _, err := DecodePulsePacket(make([]byte, MaxPulsePacketBytes+1)); err == nil {
		t.Fatal("expected error for oversized payload")
	}
	if _, err := DecodePulsePacket([]byte("{not-json")); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
	if _, err := DecodePulsePacket([]byte(`{"holon_id":"","pid":0,"cadence_ms":1000,"timestamp_ns":1}`)); err == nil {
		t.Fatal("expected error for invalid decoded packet")
	}
}

func TestEmitQuickForProject_NoListenerGraceful(t *testing.T) {
	// Emitting to an isolated temp project root with no listener running should
	// resolve the project liveness socket path and return cleanly without panicking.
	root := t.TempDir()
	_ = EmitQuickForProject(root, "holon-test", "probe", 0)
}
