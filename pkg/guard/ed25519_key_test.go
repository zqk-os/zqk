package guard

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadEd25519PrivateKeyFile_AllSupportedFormats(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}

	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER})

	cases := []struct {
		name string
		data []byte
	}{
		{
			name: "pkcs8_pem",
			data: pemBytes,
		},
		{
			name: "hex_128_private_key",
			data: []byte(hex.EncodeToString(priv) + "\n"),
		},
		{
			name: "hex_64_seed",
			data: []byte("  " + hex.EncodeToString(priv.Seed()) + "\n"),
		},
		{
			name: "raw_64_bytes",
			data: []byte(priv),
		},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keyPath := filepath.Join(dir, tc.name+".key")
			if err := fileutil.WriteFile(keyPath, tc.data, paths.FilePerm600); err != nil {
				t.Fatalf("write key fixture: %v", err)
			}

			loaded, err := LoadEd25519PrivateKeyFile(keyPath)
			if err != nil {
				t.Fatalf("LoadEd25519PrivateKeyFile(%s) failed: %v", tc.name, err)
			}
			if !bytes.Equal(loaded, priv) {
				t.Fatalf("loaded key mismatch for %s", tc.name)
			}
			loadedPub, ok := loaded.Public().(ed25519.PublicKey)
			if !ok || !bytes.Equal(loadedPub, pub) {
				t.Fatalf("derived public key mismatch for %s", tc.name)
			}
		})
	}
}

func TestLoadEd25519PrivateKeyFile_FailClosedCases(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	// Non-Ed25519 PKCS8 PEM (ECDSA P-256)
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ecPriv)
	if err != nil {
		t.Fatalf("marshal ecdsa pkcs8: %v", err)
	}
	ecPKCS8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecPKCS8})

	// EC SEC1 PEM (not PKCS8)
	ecSEC1, err := x509.MarshalECPrivateKey(ecPriv)
	if err != nil {
		t.Fatalf("marshal sec1: %v", err)
	}
	ecSEC1PEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecSEC1})

	// Corrupt 64-byte raw slice (non-hex binary bytes) where pub suffix does not match seed
	corruptRaw := bytes.Repeat([]byte{0x01}, ed25519.PrivateKeySize)
	corruptHex128 := []byte(hex.EncodeToString(corruptRaw))

	cases := []struct {
		name    string
		path    string
		data    []byte
		wantErr string
	}{
		{
			name:    "empty_path",
			path:    "   ",
			wantErr: "ed25519 private key path is required",
		},
		{
			name:    "missing_file",
			path:    filepath.Join(dir, "does-not-exist.key"),
			wantErr: "read ed25519 private key",
		},
		{
			name:    "empty_file",
			data:    []byte{},
			wantErr: "unsupported ed25519 private key format",
		},
		{
			name:    "corrupt_text",
			data:    []byte("not-a-valid-key"),
			wantErr: "unsupported ed25519 private key format",
		},
		{
			name:    "invalid_pem_body",
			data:    pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("corrupt-der")}),
			wantErr: "parse PKCS8 ed25519 private key",
		},
		{
			name:    "non_ed25519_pkcs8_ecdsa",
			data:    ecPKCS8PEM,
			wantErr: "is not an Ed25519 private key",
		},
		{
			name:    "sec1_ec_pem",
			data:    ecSEC1PEM,
			wantErr: "parse PKCS8 ed25519 private key",
		},
		{
			name:    "inconsistent_raw_64_bytes",
			data:    corruptRaw,
			wantErr: "unsupported ed25519 private key format",
		},
		{
			name:    "inconsistent_hex_128",
			data:    corruptHex128,
			wantErr: "unsupported ed25519 private key format",
		},
		{
			name:    "non_hex_64_chars",
			data:    []byte(strings.Repeat("z", ed25519SeedHexLen)),
			wantErr: "unsupported ed25519 private key format",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keyPath := tc.path
			if keyPath == "" {
				keyPath = filepath.Join(dir, tc.name+".key")
				if err := fileutil.WriteFile(keyPath, tc.data, paths.FilePerm600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
			}

			got, err := LoadEd25519PrivateKeyFile(keyPath)
			if err == nil {
				t.Fatalf("expected error for %s, got valid key", tc.name)
			}
			if got != nil {
				t.Fatalf("expected nil key on error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}
