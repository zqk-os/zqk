package community_test

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/community"
)

func TestBFTRelayEnvelope_ConstantTimePayloadHashVerification(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	env := community.BFTRelayEnvelope{
		MessageID:       "msg-consttime-1",
		ClusterID:       "cluster-1",
		OriginPeerID:    "peer-1",
		Sequence:        1,
		MaxHops:         4,
		CreatedAt:       now,
		ExpiresAt:       now.Add(30 * time.Second),
		Payload:         []byte("authenticated-relay-payload"),
		OriginSignature: make([]byte, ed25519.SignatureSize),
	}
	env.PayloadHash = env.ComputePayloadHash()

	if err := env.ValidateStatic(); err != nil {
		t.Fatalf("expected valid BFTRelayEnvelope, got: %v", err)
	}

	tampered := env
	tampered.PayloadHash = strings.Repeat("f", 64)
	if err := tampered.ValidateStatic(); !errors.Is(err, community.ErrContentHashMismatch) {
		t.Fatalf("expected ErrContentHashMismatch, got: %v", err)
	}
}
