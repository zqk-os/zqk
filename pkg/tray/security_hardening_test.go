package tray

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
)

func TestIsPrivilegedArgv_NormalizesCaseAndWhitespace(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		argv      []string
		wantToken string
	}{
		{"uppercase override", []string{"object", "promote", "--OVERRIDE"}, "--override"},
		{"mixed-case override equals", []string{"object", "promote", " --Override=true "}, "--override"},
		{"uppercase force", []string{"cache", "clear", "--FORCE"}, "--force"},
		{"uppercase delete", []string{"DELETE", "item-1"}, "delete"},
		{"mixed-case two-word verb", []string{"System", "Shutdown"}, "system shutdown"},
		{"spaced two-word verb", []string{"  IO ", " Reap  "}, "io reap"},
		{"combined verb uppercase", []string{"SYSTEM PURGE"}, "system purge"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			priv, token := IsPrivilegedArgv(tc.argv)
			if !priv || token != tc.wantToken {
				t.Fatalf("IsPrivilegedArgv(%v) = (%v, %q), want (true, %q)", tc.argv, priv, token, tc.wantToken)
			}
		})
	}
}

func TestParsePublicKeyHex_RejectsOffCurveAndMalformedKeys(t *testing.T) {
	t.Parallel()

	// Valid generated P-256 key (both raw 128-hex and 04-prefixed 130-hex) must pass.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	rawHex := fmt.Sprintf("%064x%064x", priv.PublicKey.X, priv.PublicKey.Y)
	if _, err := ParsePublicKeyHex(rawHex); err != nil {
		t.Fatalf("expected valid 128-hex P-256 key to pass, got %v", err)
	}
	if _, err := ParsePublicKeyHex("04" + rawHex); err != nil {
		t.Fatalf("expected valid 04-prefixed 130-hex P-256 key to pass, got %v", err)
	}

	// Reject off-curve points, zero point, odd length, and oversized hex.
	invalid := []struct {
		name string
		hex  string
	}{
		{"zero point", strings.Repeat("0", 128)},
		{"off-curve point (1,1)", strings.Repeat("0", 63) + "1" + strings.Repeat("0", 63) + "1"},
		{"odd length", strings.Repeat("a", 65)},
		{"oversized hex", strings.Repeat("a", 132)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePublicKeyHex(tc.hex); err == nil {
				t.Fatalf("ParsePublicKeyHex(%s) expected error, got nil", tc.name)
			}
		})
	}
}
