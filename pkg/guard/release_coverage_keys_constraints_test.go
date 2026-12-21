package guard

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"math"
	"strings"
	"testing"
)

func TestReleaseCoverageParsePublicKeyBytes(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	got, err := parsePublicKeyBytes(pemBytes)
	if err != nil {
		t.Fatalf("parse PEM key: %v", err)
	}
	if got != PublicKeyHex(&key.PublicKey) {
		t.Fatalf("PEM key = %q, want %q", got, PublicKeyHex(&key.PublicKey))
	}

	raw := strings.Repeat("AB", 64)
	got, err = parsePublicKeyBytes([]byte("  " + raw + "\n"))
	if err != nil {
		t.Fatalf("parse hex key: %v", err)
	}
	if got != strings.ToLower(raw) {
		t.Fatalf("hex key = %q, want lowercase input", got)
	}

	badHex := strings.Repeat("ZZ", 64)
	if _, err := parsePublicKeyBytes([]byte(badHex)); err == nil || !strings.Contains(err.Error(), "unsupported public key format") {
		t.Fatalf("invalid hex error = %v", err)
	}
	if _, err := parsePublicKeyBytes([]byte("short")); err == nil {
		t.Fatal("short key should be rejected")
	}

	invalidPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("not-der")})
	if _, err := parsePublicKeyBytes(invalidPEM); err == nil {
		t.Fatal("invalid DER public key should be rejected")
	}

	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-384 key: %v", err)
	}
	der384, err := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	if err != nil {
		t.Fatalf("marshal P-384 key: %v", err)
	}
	if _, err := parsePublicKeyBytes(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der384})); err == nil {
		t.Fatal("P-384 key should be rejected")
	}

	if shortHex("abc") != "abc" {
		t.Error("short hash should be unchanged")
	}
	if shortHex("0123456789abcdef") != "0123456789ab" {
		t.Errorf("shortHex = %q", shortHex("0123456789abcdef"))
	}

	coords, ok := ecdsaPublicKeyCoordinatesHex(&key.PublicKey)
	if !ok {
		t.Fatal("P-256 coordinates should encode")
	}
	if _, err := hex.DecodeString(coords); err != nil || len(coords) != 128 {
		t.Fatalf("coordinates = %q, err=%v", coords, err)
	}
	if _, ok := ecdsaPublicKeyCoordinatesHex(nil); ok {
		t.Fatal("nil public key should not encode")
	}
}

func TestReleaseCoverageValidateCapabilityConstraints(t *testing.T) {
	valid := map[string]any{
		"nil":     nil,
		"bool":    true,
		"string":  "value",
		"int":     int(1),
		"int8":    int8(1),
		"int16":   int16(1),
		"int32":   int32(1),
		"int64":   int64(1),
		"uint":    uint(1),
		"uint8":   uint8(1),
		"uint16":  uint16(1),
		"uint32":  uint32(1),
		"uint64":  uint64(1),
		"float32": float32(1.5),
		"float64": 2.5,
		"strings": []string{"a", "b"},
		"list":    []any{"a", 1, map[string]any{"nested": true}},
		"map":     map[string]any{"inner": "ok"},
	}
	if err := validateConstraintMap(valid); err != nil {
		t.Fatalf("valid constraints rejected: %v", err)
	}

	if err := validateConstraintMap(map[string]any{" ": "x"}); err == nil || !strings.Contains(err.Error(), "key must not be empty") {
		t.Fatalf("empty key error = %v", err)
	}
	for name, value := range map[string]any{
		"nan32":     float32(math.NaN()),
		"inf32":     float32(math.Inf(1)),
		"nan64":     math.NaN(),
		"inf64":     math.Inf(-1),
		"nestednan": []any{math.NaN()},
		"mapnan":    map[string]any{"value": math.Inf(1)},
	} {
		err := validateConstraintValue(name, value)
		if err == nil || !strings.Contains(err.Error(), "non-finite") {
			t.Errorf("%s error = %v, want non-finite float", name, err)
		}
	}
	if err := validateConstraintValue("unsupported", struct{}{}); err == nil || !strings.Contains(err.Error(), "unsupported value type") {
		t.Fatalf("unsupported type error = %v", err)
	}
	if err := validateConstraintMap(map[string]any{"nested": map[string]any{"": 1}}); err == nil || !strings.Contains(err.Error(), "key must not be empty") {
		t.Fatalf("nested empty key error = %v", err)
	}
}
