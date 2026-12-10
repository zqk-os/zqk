package bridge

import (
	"bytes"
	"testing"
)

func TestParse_RejectsOversizedPayload(t *testing.T) {
	t.Parallel()
	oversized := bytes.Repeat([]byte("a"), maxBridgePayloadBytes+1)
	if _, err := Parse("generic", oversized); err == nil {
		t.Fatalf("expected error for payload exceeding maxBridgePayloadBytes")
	}
}

func TestToSteerInput_NormalizesWhitespaceChannel(t *testing.T) {
	t.Parallel()
	in, err := ToSteerInput("/tmp/repo", IngressMessage{
		Channel:    "   ",
		ExternalID: "evt-1",
		Text:       "deploy",
	})
	if err != nil {
		t.Fatalf("ToSteerInput failed: %v", err)
	}
	if in.InReplyTo != "ext:generic:evt-1" {
		t.Fatalf("expected normalized InReplyTo ext:generic:evt-1, got %q", in.InReplyTo)
	}

	inUpper, err := ToSteerInput("/tmp/repo", IngressMessage{
		Channel:    "  SLACK ",
		ExternalID: "evt-2",
		Text:       "deploy",
	})
	if err != nil {
		t.Fatalf("ToSteerInput upper failed: %v", err)
	}
	if inUpper.InReplyTo != "ext:slack:evt-2" {
		t.Fatalf("expected normalized InReplyTo ext:slack:evt-2, got %q", inUpper.InReplyTo)
	}
}
