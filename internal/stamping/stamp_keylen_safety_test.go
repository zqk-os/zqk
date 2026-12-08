package stamping

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestGenerateAndVerifyStamp_InvalidKeyLengthsDoNotPanic(t *testing.T) {
	t.Parallel()

	for _, keyLen := range []int{0, 16, 31, 33, 63, 65} {
		if _, err := GenerateStamp(ed25519.PrivateKey(make([]byte, keyLen)), jwt.MapClaims{"sub": "test"}); !errors.Is(err, ErrInvalidPrivateKeySize) {
			t.Fatalf("GenerateStamp(len=%d): expected ErrInvalidPrivateKeySize, got %v", keyLen, err)
		}
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	stamp, err := GenerateStamp(priv, jwt.MapClaims{"sub": "test"})
	if err != nil {
		t.Fatalf("GenerateStamp: %v", err)
	}

	for _, keyLen := range []int{0, 16, 31, 33, 64} {
		if _, err := VerifyStamp(stamp, ed25519.PublicKey(make([]byte, keyLen))); !errors.Is(err, ErrInvalidPublicKeySize) {
			t.Fatalf("VerifyStamp(len=%d): expected ErrInvalidPublicKeySize, got %v", keyLen, err)
		}
	}

	// Sanity check valid verification still works.
	if _, err := VerifyStamp(stamp, pub); err != nil {
		t.Fatalf("VerifyStamp(valid): %v", err)
	}
}
