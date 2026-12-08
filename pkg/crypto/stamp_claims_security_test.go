package crypto

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyStamp_RejectsMissingExpiration(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubHex := hex.EncodeToString(pub)

	claimsWithoutExp := StampClaims{
		Commit:  "abc123",
		AgentID: "agent-1",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt: jwt.NewNumericDate(time.Now()),
			Issuer:   stampIssuer,
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claimsWithoutExp)
	signed, err := token.SignedString(priv)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	if got, err := VerifyStamp(signed, pubHex); err == nil {
		t.Fatalf("expected error for stamp without exp claim, got %+v", got)
	}
}

func TestVerifyStamp_RejectsWrongOrEmptyIssuer(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubHex := hex.EncodeToString(pub)

	for _, iss := range []string{"", "evil-issuer", "zqk-agent-other"} {
		claims := StampClaims{
			Commit:  "abc123",
			AgentID: "agent-1",
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
				Issuer:    iss,
			},
		}
		token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
		signed, err := token.SignedString(priv)
		if err != nil {
			t.Fatalf("sign token (iss=%q): %v", iss, err)
		}
		if got, err := VerifyStamp(signed, pubHex); err == nil {
			t.Fatalf("expected error for wrong issuer %q, got %+v", iss, got)
		}
	}
}
