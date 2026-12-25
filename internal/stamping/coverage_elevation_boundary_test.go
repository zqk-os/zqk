// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package stamping

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// fakeEdDSAMethod impersonates the "EdDSA" algorithm name without being
// *jwt.SigningMethodEd25519 so VerifyStamp's concrete-type check is exercised.
type fakeEdDSAMethod struct{}

func (fakeEdDSAMethod) Verify(string, []byte, any) error { return nil }

func (fakeEdDSAMethod) Sign(string, any) ([]byte, error) { return []byte("sig"), nil }

func (fakeEdDSAMethod) Alg() string { return jwt.SigningMethodEdDSA.Alg() }

func TestVerifyStamp_UnexpectedSigningMethodConcreteType(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	stamp, err := GenerateStamp(priv, jwt.MapClaims{"sub": "agent-boundary"})
	if err != nil {
		t.Fatalf("GenerateStamp: %v", err)
	}

	jwt.RegisterSigningMethod(jwt.SigningMethodEdDSA.Alg(), func() jwt.SigningMethod {
		return fakeEdDSAMethod{}
	})
	t.Cleanup(func() {
		jwt.RegisterSigningMethod(jwt.SigningMethodEdDSA.Alg(), func() jwt.SigningMethod {
			return jwt.SigningMethodEdDSA
		})
	})

	_, err = VerifyStamp(stamp, pub)
	if !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp, got %v", err)
	}
	if !errors.Is(err, ErrInvalidMethod) {
		t.Fatalf("expected wrapped ErrInvalidMethod, got %v", err)
	}
}

func TestVerifyStamp_AlgorithmAndTemporalClaimBoundaries(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	// HS256 token must be rejected by WithValidMethods(["EdDSA"]).
	hsTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "hs"}).SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("sign HS256 token: %v", err)
	}
	if _, err := VerifyStamp(hsTok, pub); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for HS256 token, got %v", err)
	}

	// Expired token must fail validation with ErrInvalidStamp.
	expiredStamp, err := GenerateStamp(priv, jwt.MapClaims{
		"sub": "expired",
		"exp": time.Now().Add(-time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("GenerateStamp expired: %v", err)
	}
	if _, err := VerifyStamp(expiredStamp, pub); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for expired token, got %v", err)
	}

	// Future not-before token must fail validation with ErrInvalidStamp.
	futureStamp, err := GenerateStamp(priv, jwt.MapClaims{
		"sub": "future",
		"nbf": time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("GenerateStamp future: %v", err)
	}
	if _, err := VerifyStamp(futureStamp, pub); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for future nbf token, got %v", err)
	}
}

func TestVerifiedMapClaims_Boundaries(t *testing.T) {
	if _, err := verifiedMapClaims(nil); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for nil token, got %v", err)
	}
	if _, err := verifiedMapClaims(&jwt.Token{Valid: false, Claims: jwt.MapClaims{"a": "b"}}); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for invalid token, got %v", err)
	}
	if _, err := verifiedMapClaims(&jwt.Token{Valid: true, Claims: jwt.RegisteredClaims{}}); !errors.Is(err, ErrInvalidStamp) {
		t.Fatalf("expected ErrInvalidStamp for non-MapClaims, got %v", err)
	}

	claims, err := verifiedMapClaims(&jwt.Token{Valid: true, Claims: jwt.MapClaims{"actor": "craftsman"}})
	if err != nil {
		t.Fatalf("verifiedMapClaims valid token: %v", err)
	}
	if claims["actor"] != "craftsman" {
		t.Fatalf("expected actor=craftsman, got %v", claims["actor"])
	}
}

func TestGetAuthorizedPublicKey_ValidEnvRoundtrip(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	t.Setenv("ZQK_AGENT_PUB_KEY", base64.StdEncoding.EncodeToString(pub))

	gotPub, err := GetAuthorizedPublicKey()
	if err != nil {
		t.Fatalf("GetAuthorizedPublicKey: %v", err)
	}
	stamp, err := GenerateStamp(priv, jwt.MapClaims{"role": "steward"})
	if err != nil {
		t.Fatalf("GenerateStamp: %v", err)
	}
	claims, err := VerifyStamp(stamp, gotPub)
	if err != nil {
		t.Fatalf("VerifyStamp with authorized key: %v", err)
	}
	if claims["role"] != "steward" {
		t.Fatalf("expected role=steward, got %v", claims["role"])
	}
}
