package agent

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestGenerateAndVerifyStamp_InvalidKeyLengthsDoNotPanic(t *testing.T) {
	t.Parallel()

	for _, keyLen := range []int{0, 16, 32, 63, 65} {
		_, err := GenerateStamp(ed25519.PrivateKey(make([]byte, keyLen)), jwt.MapClaims{"sub": "test"})
		if err == nil || !strings.Contains(err.Error(), "invalid private key size") {
			t.Fatalf("GenerateStamp(len=%d): expected invalid private key size error, got %v", keyLen, err)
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
		_, err := VerifyStamp(stamp, ed25519.PublicKey(make([]byte, keyLen)))
		if err == nil || !strings.Contains(err.Error(), "invalid public key size") {
			t.Fatalf("VerifyStamp(len=%d): expected invalid public key size error, got %v", keyLen, err)
		}
	}

	if _, err := VerifyStamp(stamp, pub); err != nil {
		t.Fatalf("VerifyStamp(valid): %v", err)
	}
}
