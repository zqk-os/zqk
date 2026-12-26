// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package crypto

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyStampKeyFunc_RejectsInvalidAndAcceptsEdDSA(t *testing.T) {
	t.Parallel()

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	keyFunc := verifyStampKeyFunc(pub)

	cases := []struct {
		name    string
		token   *jwt.Token
		wantErr string
	}{
		{
			name:    "nil token",
			token:   nil,
			wantErr: "unexpected signing method: <nil>",
		},
		{
			name:    "hmac signing method",
			token:   jwt.New(jwt.SigningMethodHS256),
			wantErr: "unexpected signing method: HS256",
		},
		{
			name:    "none signing method",
			token:   jwt.New(jwt.SigningMethodNone),
			wantErr: "unexpected signing method: none",
		},
		{
			name:    "nil signing method",
			token:   &jwt.Token{Header: map[string]any{"alg": "custom"}},
			wantErr: "unexpected signing method: custom",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotKey, keyErr := keyFunc(tc.token)
			if keyErr == nil {
				t.Fatalf("expected error containing %q, got key %v", tc.wantErr, gotKey)
			}
			if !strings.Contains(keyErr.Error(), tc.wantErr) {
				t.Fatalf("unexpected error: got %q, want substring %q", keyErr.Error(), tc.wantErr)
			}
		})
	}

	gotKey, err := keyFunc(jwt.New(jwt.SigningMethodEdDSA))
	if err != nil {
		t.Fatalf("expected EdDSA token to succeed, got error: %v", err)
	}
	gotPub, ok := gotKey.(ed25519.PublicKey)
	if !ok || !pub.Equal(gotPub) {
		t.Fatalf("returned key did not match expected Ed25519 public key")
	}
}

func TestExtractValidStampClaims_BoundaryChecks(t *testing.T) {
	t.Parallel()

	wantClaims := &StampClaims{
		Commit:  "deadbeef",
		AgentID: "agent-boundary",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    stampIssuer,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}

	rejectCases := []struct {
		name  string
		token *jwt.Token
	}{
		{name: "nil token", token: nil},
		{name: "wrong claims type", token: &jwt.Token{Claims: jwt.MapClaims{"commit": "x"}, Valid: true}},
		{name: "valid false", token: &jwt.Token{Claims: wantClaims, Valid: false}},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractValidStampClaims(tc.token)
			if err == nil {
				t.Fatalf("expected error for %s, got claims %+v", tc.name, got)
			}
			if got != nil {
				t.Fatalf("expected nil claims on error, got %+v", got)
			}
			if !strings.Contains(err.Error(), "invalid stamp claims") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	got, err := extractValidStampClaims(&jwt.Token{Claims: wantClaims, Valid: true})
	if err != nil {
		t.Fatalf("expected valid token claims to succeed, got: %v", err)
	}
	if got.Commit != wantClaims.Commit || got.AgentID != wantClaims.AgentID {
		t.Fatalf("unexpected claims returned: %+v", got)
	}
}

func TestVerifyStamp_NotBeforeFutureAndUppercaseHexKeys(t *testing.T) {
	t.Parallel()

	kp := generateTestEd25519HexKeys(t)

	// Uppercase hex encoding is valid and must round-trip cleanly.
	stamp, err := GenerateStamp("commit-upper", "agent-upper", strings.ToUpper(kp.privHex))
	if err != nil {
		t.Fatalf("GenerateStamp uppercase hex failed: %v", err)
	}
	claims, err := VerifyStamp(stamp, strings.ToUpper(kp.pubHex))
	if err != nil {
		t.Fatalf("VerifyStamp uppercase hex failed: %v", err)
	}
	if claims.Commit != "commit-upper" || claims.AgentID != "agent-upper" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Token with future NotBefore (nbf) must be rejected deterministically.
	futureClaims := StampClaims{
		Commit:  "future-commit",
		AgentID: "future-agent",
		RegisteredClaims: jwt.RegisteredClaims{
			NotBefore: jwt.NewNumericDate(time.Now().Add(2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(4 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    stampIssuer,
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, futureClaims).SignedString(kp.priv)
	if err != nil {
		t.Fatalf("sign future nbf token: %v", err)
	}
	if got, verifyErr := VerifyStamp(signed, kp.pubHex); verifyErr == nil {
		t.Fatalf("expected future nbf token to fail verification, got %+v", got)
	}
}
