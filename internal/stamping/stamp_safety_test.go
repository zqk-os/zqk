package stamping

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestGenerateAndVerifyStamp_KeyLengthAndNilGuards(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	if _, err := GenerateStamp(nil, jwt.MapClaims{"sub": "a"}); !errors.Is(err, ErrInvalidPrivateKeySize) {
		t.Fatalf("expected ErrInvalidPrivateKeySize for nil privkey, got %v", err)
	}
	if _, err := GenerateStamp(make(ed25519.PrivateKey, 32), jwt.MapClaims{"sub": "a"}); !errors.Is(err, ErrInvalidPrivateKeySize) {
		t.Fatalf("expected ErrInvalidPrivateKeySize for short privkey, got %v", err)
	}

	// Nil claims should succeed with empty MapClaims without panicking.
	tok, err := GenerateStamp(priv, nil)
	if err != nil {
		t.Fatalf("GenerateStamp with nil claims: %v", err)
	}
	if _, err := VerifyStamp(tok, pub); err != nil {
		t.Fatalf("VerifyStamp valid token: %v", err)
	}

	if _, err := VerifyStamp(tok, nil); !errors.Is(err, ErrInvalidPublicKeySize) {
		t.Fatalf("expected ErrInvalidPublicKeySize for nil pubkey, got %v", err)
	}
	if _, err := VerifyStamp(tok, make(ed25519.PublicKey, 16)); !errors.Is(err, ErrInvalidPublicKeySize) {
		t.Fatalf("expected ErrInvalidPublicKeySize for short pubkey, got %v", err)
	}
	if _, err := VerifyStamp("   ", pub); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for blank stamp, got %v", err)
	}
}
