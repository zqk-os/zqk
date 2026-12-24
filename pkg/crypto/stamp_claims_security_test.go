package crypto

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyStamp_RejectsMissingExpiration(t *testing.T) {
	t.Parallel()

	kp := generateTestEd25519HexKeys(t)

	claimsWithoutExp := StampClaims{
		Commit:  "abc123",
		AgentID: "agent-1",
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt: jwt.NewNumericDate(time.Now()),
			Issuer:   stampIssuer,
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claimsWithoutExp)
	signed, err := token.SignedString(kp.priv)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	if got, err := VerifyStamp(signed, kp.pubHex); err == nil {
		t.Fatalf("expected error for stamp without exp claim, got %+v", got)
	}
}

func TestVerifyStamp_RejectsWrongOrEmptyIssuer(t *testing.T) {
	t.Parallel()

	kp := generateTestEd25519HexKeys(t)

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
		signed, err := token.SignedString(kp.priv)
		if err != nil {
			t.Fatalf("sign token (iss=%q): %v", iss, err)
		}
		if got, err := VerifyStamp(signed, kp.pubHex); err == nil {
			t.Fatalf("expected error for wrong issuer %q, got %+v", iss, got)
		}
	}
}
