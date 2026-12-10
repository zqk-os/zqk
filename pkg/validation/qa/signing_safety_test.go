package qa

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifySignature_RejectsMalformedAndOffCurvePublicKeys(t *testing.T) {
	signer, err := NewAuditorSigner("")
	if err != nil {
		t.Fatalf("NewAuditorSigner failed: %v", err)
	}
	data := []byte("payload")
	sig, err := signer.Sign(data)
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}

	cases := []struct {
		name   string
		pubHex string
	}{
		{"too_short_64", strings.Repeat("a", 64)},
		{"too_long_130", strings.Repeat("a", 130)},
		{"non_hex_128", strings.Repeat("z", 128)},
		{"zero_off_curve_128", strings.Repeat("0", 128)},
	}
	for _, tc := range cases {
		if err := VerifySignature(tc.pubHex, data, sig); err == nil {
			t.Errorf("%s: expected VerifySignature error, got nil", tc.name)
		}
	}
}

func TestGetAuditorPublicKeyHex_RejectsNonP256Curve(t *testing.T) {
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-384 key: %v", err)
	}

	tmpDir := t.TempDir()

	// P-384 private key PEM
	privDER, err := x509.MarshalECPrivateKey(p384Key)
	if err != nil {
		t.Fatalf("marshal P-384 private key: %v", err)
	}
	privPath := filepath.Join(tmpDir, "p384.priv")
	if err := fileutil.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privDER}), paths.FilePerm600); err != nil {
		t.Fatalf("write priv key: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(privPath); err == nil {
		t.Fatal("expected error for P-384 private key PEM")
	}

	// P-384 public key PEM
	pubDER, err := x509.MarshalPKIXPublicKey(&p384Key.PublicKey)
	if err != nil {
		t.Fatalf("marshal P-384 public key: %v", err)
	}
	pubPath := filepath.Join(tmpDir, "p384.pub")
	if err := fileutil.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), paths.FilePerm644); err != nil {
		t.Fatalf("write pub key: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(pubPath); err == nil {
		t.Fatal("expected error for P-384 public key PEM")
	}
}

func TestAuditorSigner_NilGuards(t *testing.T) {
	var nilSigner *AuditorSigner
	if _, err := nilSigner.Sign([]byte("x")); err == nil {
		t.Fatal("expected error for nil AuditorSigner.Sign")
	}
	if nilSigner.PublicKey() != "" {
		t.Fatal("expected empty PublicKey for nil AuditorSigner")
	}
	if nilSigner.PrivateKey() != nil {
		t.Fatal("expected nil PrivateKey for nil AuditorSigner")
	}

	zeroSigner := &AuditorSigner{}
	if _, err := zeroSigner.Sign([]byte("x")); err == nil {
		t.Fatal("expected error for uninitialized AuditorSigner.Sign")
	}
	if zeroSigner.PublicKey() != "" {
		t.Fatal("expected empty PublicKey for uninitialized AuditorSigner")
	}
}
