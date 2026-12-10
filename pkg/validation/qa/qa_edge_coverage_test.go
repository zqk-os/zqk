package qa

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

func TestQAEdgeCoverage_DeliverablesSigningAndTokens(t *testing.T) {
	// IsCompletedStatus
	if !IsCompletedStatus("complete") || !IsCompletedStatus("COMPLETED") || IsCompletedStatus("in_progress") {
		t.Fatalf("unexpected IsCompletedStatus results")
	}

	// extractPathsFromUntypedMap
	gotPaths := extractPathsFromUntypedMap(map[any]any{
		"path":     "pkg/a.go",
		"artifact": "pkg/b.go",
		"file":     "pkg/c.go",
		123:        "ignored",
	})
	if len(gotPaths) != 3 {
		t.Fatalf("expected 3 extracted paths, got %v", gotPaths)
	}

	// BuildQASuccessObject
	obj, err := BuildQASuccessObject("BLI-001", "sig-hex", "pub-hex")
	if err != nil || obj == nil {
		t.Fatalf("BuildQASuccessObject failed: (%v, %v)", obj, err)
	}

	// GetAuditorPublicKeyHex: empty, missing, invalid PEM, private key PEM, ECDSA public PEM, non-ECDSA RSA public PEM.
	tmp := t.TempDir()
	if _, err := GetAuditorPublicKeyHex(""); err == nil {
		t.Fatalf("expected error for empty key path")
	}
	if _, err := GetAuditorPublicKeyHex(filepath.Join(tmp, "missing.pem")); err == nil {
		t.Fatalf("expected error for missing key file")
	}
	badPEM := filepath.Join(tmp, "bad.pem")
	_ = fileutil.WriteStandardFile(badPEM, []byte("not-a-pem"))
	if _, err := GetAuditorPublicKeyHex(badPEM); err == nil {
		t.Fatalf("expected error for invalid PEM")
	}

	privPath := filepath.Join(tmp, "auditor.pem")
	signer, err := NewAuditorSigner(privPath)
	if err != nil {
		t.Fatalf("NewAuditorSigner: %v", err)
	}
	gotPub, err := GetAuditorPublicKeyHex(privPath)
	if err != nil || gotPub == "" {
		t.Fatalf("GetAuditorPublicKeyHex(priv) = (%q, %v), want non-empty", gotPub, err)
	}

	// PKIX ECDSA public key PEM
	pubDER, err := x509.MarshalPKIXPublicKey(&signer.PrivateKey().PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	pubPath := filepath.Join(tmp, "pub.pem")
	_ = fileutil.WriteStandardFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	if hex2, err := GetAuditorPublicKeyHex(pubPath); err != nil || hex2 != gotPub {
		t.Fatalf("GetAuditorPublicKeyHex(pub) = (%q, %v), want %q", hex2, err, gotPub)
	}

	// Non-ECDSA RSA public key PEM
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	rsaDER, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey rsa: %v", err)
	}
	rsaPath := filepath.Join(tmp, "rsa_pub.pem")
	_ = fileutil.WriteStandardFile(rsaPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: rsaDER}))
	if _, err := GetAuditorPublicKeyHex(rsaPath); err == nil {
		t.Fatalf("expected error for non-ECDSA public key")
	}

	// AuditorService.projectRoot, saveIDE, loadIDE round-trip in isolated temp working dir.
	t.Chdir(tmp)
	svc := &AuditorService{gate: &AuditorGate{projectRoot: tmp}}
	if svc.projectRoot() != tmp {
		t.Fatalf("expected projectRoot=%q, got %q", tmp, svc.projectRoot())
	}
	emptySvc := &AuditorService{}
	if emptySvc.projectRoot() != "" {
		t.Fatalf("expected empty projectRoot, got %q", emptySvc.projectRoot())
	}
	if cur := svc.loadIDE(); cur.Offset != 0 {
		t.Fatalf("expected zero cursor before save, got %+v", cur)
	}
	wantCur := walutil.ReplayCursor{Offset: 42}
	if err := svc.saveIDE(wantCur); err != nil {
		t.Fatalf("saveIDE: %v", err)
	}
	if gotCur := svc.loadIDE(); gotCur.Offset != 42 {
		t.Fatalf("expected cursor offset 42 after saveIDE, got %+v", gotCur)
	}
}
