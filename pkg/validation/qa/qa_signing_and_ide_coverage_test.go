package qa

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

func TestGetAuditorPublicKeyHex_AllBranches(t *testing.T) {
	if _, err := GetAuditorPublicKeyHex(""); err == nil {
		t.Fatal("expected error for empty key path")
	}
	if _, err := GetAuditorPublicKeyHex(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("expected error for missing key file")
	}

	dir := t.TempDir()

	// Invalid PEM
	badPEM := filepath.Join(dir, "bad.pem")
	if err := fileutil.WriteFile(badPEM, []byte("not-pem-data"), paths.FilePerm600); err != nil {
		t.Fatalf("write bad.pem: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(badPEM); err == nil || !strings.Contains(err.Error(), "decode PEM") {
		t.Fatalf("expected decode PEM error, got %v", err)
	}

	// Valid EC PRIVATE KEY generated via NewAuditorSigner
	ecPrivPath := filepath.Join(dir, "ec_priv.pem")
	signer, err := NewAuditorSigner(ecPrivPath)
	if err != nil {
		t.Fatalf("NewAuditorSigner: %v", err)
	}
	gotFromPriv, err := GetAuditorPublicKeyHex(ecPrivPath)
	if err != nil {
		t.Fatalf("GetAuditorPublicKeyHex(EC PRIVATE KEY): %v", err)
	}
	if gotFromPriv != signer.PublicKey() {
		t.Fatalf("pubkey mismatch: got %s want %s", gotFromPriv, signer.PublicKey())
	}

	// Corrupt EC PRIVATE KEY DER
	badECPriv := filepath.Join(dir, "bad_ec_priv.pem")
	if err := fileutil.WriteFile(badECPriv, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte("corrupt")}), paths.FilePerm600); err != nil {
		t.Fatalf("write bad_ec_priv: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(badECPriv); err == nil || !strings.Contains(err.Error(), "parse EC private key") {
		t.Fatalf("expected parse EC private key error, got %v", err)
	}

	// Valid ECDSA PUBLIC KEY (PKIX)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	pkixBytes, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal pkix: %v", err)
	}
	ecPubPath := filepath.Join(dir, "ec_pub.pem")
	if err := fileutil.WriteFile(ecPubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkixBytes}), paths.FilePerm600); err != nil {
		t.Fatalf("write ec_pub: %v", err)
	}
	gotFromPub, err := GetAuditorPublicKeyHex(ecPubPath)
	if err != nil {
		t.Fatalf("GetAuditorPublicKeyHex(PUBLIC KEY): %v", err)
	}
	if len(gotFromPub) != 128 {
		t.Fatalf("expected 128-char hex pubkey, got len %d", len(gotFromPub))
	}

	// Corrupt PKIX PUBLIC KEY
	badPubPath := filepath.Join(dir, "bad_pub.pem")
	if err := fileutil.WriteFile(badPubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("corrupt")}), paths.FilePerm600); err != nil {
		t.Fatalf("write bad_pub: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(badPubPath); err == nil || !strings.Contains(err.Error(), "parse PKIX") {
		t.Fatalf("expected parse PKIX error, got %v", err)
	}

	// Non-ECDSA (RSA) PUBLIC KEY
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	rsaPKIX, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal rsa pkix: %v", err)
	}
	rsaPubPath := filepath.Join(dir, "rsa_pub.pem")
	if err := fileutil.WriteFile(rsaPubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: rsaPKIX}), paths.FilePerm600); err != nil {
		t.Fatalf("write rsa_pub: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(rsaPubPath); err == nil || !strings.Contains(err.Error(), "not ECDSA") {
		t.Fatalf("expected non-ECDSA error, got %v", err)
	}

	// Unsupported PEM block type
	unsupportedPath := filepath.Join(dir, "cert.pem")
	if err := fileutil.WriteFile(unsupportedPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("abc")}), paths.FilePerm600); err != nil {
		t.Fatalf("write cert.pem: %v", err)
	}
	if _, err := GetAuditorPublicKeyHex(unsupportedPath); err == nil || !strings.Contains(err.Error(), "unsupported PEM block type") {
		t.Fatalf("expected unsupported PEM block type error, got %v", err)
	}
}

func TestDefaultAuditorPrivKeyPathAndBuildQASuccessObject(t *testing.T) {
	if got := DefaultAuditorPrivKeyPath(""); got != "" {
		t.Fatalf("expected empty path for empty root, got %q", got)
	}
	if got := AuditorPrivateKeyPath("/repo"); !strings.HasSuffix(got, filepath.Join(".zqk", "keystore", "auditor.priv")) {
		t.Fatalf("unexpected auditor priv key path: %q", got)
	}

	obj, err := BuildQASuccessObject("BLI-QA-1", "deadbeef", "cafebabe")
	if err != nil {
		t.Fatalf("BuildQASuccessObject: %v", err)
	}
	if obj[objects.FieldKeyItemID] != "BLI-QA-1" {
		t.Fatalf("unexpected item_id: %v", obj[objects.FieldKeyItemID])
	}
	if obj[objects.FieldKeyTitle] != QASuccessTitle("BLI-QA-1") {
		t.Fatalf("unexpected title: %v", obj[objects.FieldKeyTitle])
	}
	if obj[objects.FieldKeySignature] != "deadbeef" || obj[objects.FieldKeyPublicKey] != "cafebabe" {
		t.Fatalf("unexpected signature/public_key fields: %+v", obj)
	}
}

func TestAuditorService_ProjectRootAndIDECursorRoundTrip(t *testing.T) {
	t.Chdir(t.TempDir())

	svc := &AuditorService{}
	if got := svc.projectRoot(); got != "" {
		t.Fatalf("expected empty projectRoot, got %q", got)
	}
	svc.gate = &AuditorGate{projectRoot: "/tmp/qa-root"}
	if got := svc.projectRoot(); got != "/tmp/qa-root" {
		t.Fatalf("expected gate projectRoot, got %q", got)
	}

	// Missing IDE file returns zero cursor.
	if c := svc.loadIDE(); c.Offset != 0 || c.Seq != 0 {
		t.Fatalf("expected zero cursor on missing file, got %+v", c)
	}

	// Save and load round-trip.
	want := walutil.ReplayCursor{Offset: 1024, Seq: 7}
	if err := svc.saveIDE(want); err != nil {
		t.Fatalf("saveIDE: %v", err)
	}
	got := svc.loadIDE()
	if got.Offset != want.Offset || got.Seq != want.Seq {
		t.Fatalf("loadIDE mismatch: got %+v want %+v", got, want)
	}

	// Corrupt IDE file returns zero cursor.
	if err := fileutil.WriteFile(svc.getIDEPath(), []byte("not-a-valid-cursor"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt IDE file: %v", err)
	}
	if c := svc.loadIDE(); c.Offset != 0 || c.Seq != 0 {
		t.Fatalf("expected zero cursor on corrupt file, got %+v", c)
	}
}

func TestAuditorService_Run_ReplaysAndCancelsCleanly(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	wal, err := lifecycle.NewLifecycleEventWAL(filepath.Join(dir, "wal"))
	if err != nil {
		t.Fatalf("NewWAL: %v", err)
	}

	svc := &AuditorService{wal: wal}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = svc.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Run, got %v", err)
	}
}
