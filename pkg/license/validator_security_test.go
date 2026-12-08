package license

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestValidator_Verify_RejectsMissingExpiration(t *testing.T) {
	pub, priv := generateTestKeys(t)
	validator := NewValidator(pub)

	claims := Claims{
		Features: []string{"relay_access"},
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: "zqk-billing",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	signed, err := token.SignedString(priv)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	if _, err := validator.Verify(signed); err == nil {
		t.Fatal("expected token without exp claim to be rejected")
	} else if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got: %v", err)
	}
}

func TestValidator_Verify_GuardsInvalidKeyLengthAndNilReceivers(t *testing.T) {
	pub, priv := generateTestKeys(t)
	validToken := createToken(t, priv, []string{"relay_access"}, time.Now().Add(time.Hour))

	var nilValidator *Validator
	if _, err := nilValidator.Verify(validToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for nil validator, got: %v", err)
	}
	if _, err := nilValidator.RequireFeature(validToken, "relay_access"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for nil validator RequireFeature, got: %v", err)
	}

	var nilClaims *Claims
	if nilClaims.HasFeature("relay_access") {
		t.Fatal("expected nil Claims.HasFeature to return false")
	}

	for _, badKey := range []ed25519.PublicKey{nil, {}, make(ed25519.PublicKey, 16), make(ed25519.PublicKey, 64)} {
		v := NewValidator(badKey)
		if _, err := v.Verify(validToken); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("expected ErrInvalidToken for key len %d, got: %v", len(badKey), err)
		}
	}

	if _, err := NewValidator(pub).Verify("   \n\t  "); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for blank token, got: %v", err)
	}
}

func TestNewValidator_DefensiveKeyCopyAndWhitespaceTrim(t *testing.T) {
	pub, priv := generateTestKeys(t)
	keyCopy := append(ed25519.PublicKey(nil), pub...)
	validator := NewValidator(keyCopy)

	// Mutate caller's slice after construction; validator must remain unaffected.
	for i := range keyCopy {
		keyCopy[i] ^= 0xff
	}

	token := createToken(t, priv, []string{"mesh_federation"}, time.Now().Add(time.Hour))
	claims, err := validator.Verify("  " + token + "\n")
	if err != nil {
		t.Fatalf("expected valid verification after caller key mutation and whitespace padding, got: %v", err)
	}
	if !claims.HasFeature("mesh_federation") {
		t.Fatal("expected mesh_federation feature")
	}
}
