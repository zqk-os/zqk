package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func mustGenerateTestKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate ed25519 key: %v", err)
	}
	return pub, priv
}

func mustGenerateTestPublicKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	pub, priv := mustGenerateTestKeyPair(t)
	if len(priv) != ed25519.PrivateKeySize {
		t.Fatalf("unexpected private key length %d", len(priv))
	}
	return pub
}

func TestCryptoGenerateAndVerifyStamp(t *testing.T) {
	pub, priv := mustGenerateTestKeyPair(t)

	claims := jwt.MapClaims{
		"sub": "agent-007",
		"iss": "zqk:test",
	}

	stamp, err := GenerateStamp(priv, claims)
	if err != nil {
		t.Fatalf("GenerateStamp failed: %v", err)
	}
	if stamp == "" {
		t.Fatal("GenerateStamp returned empty stamp")
	}

	verifiedClaims, err := VerifyStamp(stamp, pub)
	if err != nil {
		t.Fatalf("VerifyStamp failed: %v", err)
	}

	if verifiedClaims["sub"] != "agent-007" {
		t.Errorf("expected sub 'agent-007', got %v", verifiedClaims["sub"])
	}
}

func TestGetAuthorizedPublicKey_FailClosed(t *testing.T) {
	// Ensure ZQK_AGENT_PUB_KEY is empty
	t.Setenv(zqkenv.AgentPubKey().Key, "")
	_, err := GetAuthorizedPublicKey()
	if err == nil {
		t.Fatal("expected error when ZQK_AGENT_PUB_KEY is unset, got nil")
	}
}

func TestGetAuthorizedPublicKey_Success(t *testing.T) {
	pub := mustGenerateTestPublicKey(t)
	keyB64 := base64.StdEncoding.EncodeToString(pub)
	t.Setenv(zqkenv.AgentPubKey().Key, keyB64)

	gotPub, err := GetAuthorizedPublicKey()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(gotPub) != string(pub) {
		t.Fatal("retrieved public key does not match configured key")
	}
}

func TestGetAuthorizedPublicKey_InvalidErrors(t *testing.T) {
	// Invalid base64
	t.Setenv(zqkenv.AgentPubKey().Key, "invalid base64!!!")
	if _, err := GetAuthorizedPublicKey(); err == nil {
		t.Fatal("expected error for invalid base64")
	}

	// Invalid key length
	shortB64 := base64.StdEncoding.EncodeToString([]byte("short-key"))
	t.Setenv(zqkenv.AgentPubKey().Key, shortB64)
	if _, err := GetAuthorizedPublicKey(); err == nil {
		t.Fatal("expected error for wrong key size")
	}
}

func TestVerifyStamp_Invalid(t *testing.T) {
	pub := mustGenerateTestPublicKey(t)
	if _, err := VerifyStamp("not-a-valid-jwt-token", pub); err == nil {
		t.Fatal("expected error when verifying invalid stamp")
	}
}
