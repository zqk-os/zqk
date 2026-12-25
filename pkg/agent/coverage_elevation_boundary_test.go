package agent

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type nonEd25519SigningMethod struct {
	alg string
}

func (m *nonEd25519SigningMethod) Verify(_ string, _ []byte, _ any) error {
	return errors.New("not supported")
}

func (m *nonEd25519SigningMethod) Sign(_ string, _ any) ([]byte, error) {
	return []byte("stub-sig"), nil
}

func (m *nonEd25519SigningMethod) Alg() string {
	return m.alg
}

func TestVerifyStamp_FailClosedBoundaries(t *testing.T) {
	pubA, privA := mustGenerateTestKeyPair(t)
	pubB := mustGenerateTestPublicKey(t)

	validStamp, err := GenerateStamp(privA, jwt.MapClaims{
		"sub": "agent-boundary",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("GenerateStamp failed: %v", err)
	}

	expiredStamp, err := GenerateStamp(privA, jwt.MapClaims{
		"sub": "agent-expired",
		"exp": time.Now().Add(-time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("GenerateStamp expired failed: %v", err)
	}

	hmacStamp, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "agent-hmac",
	}).SignedString([]byte("shared-secret"))
	if err != nil {
		t.Fatalf("HS256 SignedString failed: %v", err)
	}

	noneStamp, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub": "agent-none",
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("None SignedString failed: %v", err)
	}

	parts := strings.Split(validStamp, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	tamperedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"agent-tampered"}`))
	tamperedStamp := strings.Join([]string{parts[0], tamperedPayload, parts[2]}, ".")

	cases := []struct {
		name  string
		stamp string
		key   ed25519.PublicKey
	}{
		{name: "empty_stamp", stamp: "", key: pubA},
		{name: "wrong_public_key", stamp: validStamp, key: pubB},
		{name: "expired_stamp", stamp: expiredStamp, key: pubA},
		{name: "hmac_algorithm_rejected", stamp: hmacStamp, key: pubA},
		{name: "none_algorithm_rejected", stamp: noneStamp, key: pubA},
		{name: "tampered_payload_rejected", stamp: tamperedStamp, key: pubA},
		{name: "short_public_key", stamp: validStamp, key: ed25519.PublicKey("short")},
		{name: "oversized_public_key", stamp: validStamp, key: make(ed25519.PublicKey, ed25519.PublicKeySize+1)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, verifyErr := VerifyStamp(tc.stamp, tc.key); verifyErr == nil {
				t.Fatalf("case %s: expected VerifyStamp error, got nil", tc.name)
			}
		})
	}
}

func TestVerifyStamp_UnexpectedSigningMethodDefenseInDepth(t *testing.T) {
	pub, priv := mustGenerateTestKeyPair(t)
	edAlg := jwt.SigningMethodEdDSA.Alg()

	stubMethod := &nonEd25519SigningMethod{alg: edAlg}
	stamp, err := jwt.NewWithClaims(stubMethod, jwt.MapClaims{"sub": "agent-confused"}).SignedString(nil)
	if err != nil {
		t.Fatalf("stub SignedString failed: %v", err)
	}

	jwt.RegisterSigningMethod(edAlg, func() jwt.SigningMethod {
		return stubMethod
	})
	t.Cleanup(func() {
		jwt.RegisterSigningMethod(edAlg, func() jwt.SigningMethod {
			return jwt.SigningMethodEdDSA
		})
	})

	_, verifyErr := VerifyStamp(stamp, pub)
	if verifyErr == nil {
		t.Fatal("expected VerifyStamp to reject non-Ed25519 method registered under EdDSA")
	}
	if !strings.Contains(verifyErr.Error(), "unexpected signing method") {
		t.Fatalf("expected unexpected signing method error, got: %v", verifyErr)
	}

	// Restore explicitly and verify genuine Ed25519 verification still succeeds.
	jwt.RegisterSigningMethod(edAlg, func() jwt.SigningMethod {
		return jwt.SigningMethodEdDSA
	})
	genuineStamp, err := GenerateStamp(priv, jwt.MapClaims{"sub": "agent-genuine"})
	if err != nil {
		t.Fatalf("GenerateStamp failed: %v", err)
	}
	claims, err := VerifyStamp(genuineStamp, pub)
	if err != nil {
		t.Fatalf("VerifyStamp failed after restore: %v", err)
	}
	if claims["sub"] != "agent-genuine" {
		t.Fatalf("expected sub agent-genuine, got %v", claims["sub"])
	}
}

func TestGenerateStamp_InvalidPrivateKeyBoundaries(t *testing.T) {
	invalidKeys := []struct {
		name string
		key  ed25519.PrivateKey
	}{
		{name: "nil_key", key: nil},
		{name: "empty_key", key: ed25519.PrivateKey{}},
		{name: "half_size_key", key: make(ed25519.PrivateKey, ed25519.PublicKeySize)},
		{name: "oversized_key", key: make(ed25519.PrivateKey, ed25519.PrivateKeySize+1)},
	}

	for _, tc := range invalidKeys {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := GenerateStamp(tc.key, jwt.MapClaims{"sub": "agent-invalid"}); err == nil {
				t.Fatalf("case %s: expected GenerateStamp error, got nil", tc.name)
			}
		})
	}
}
