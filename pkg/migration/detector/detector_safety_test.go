package detector

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBuildPowerShellAuthenticodeCommand_PreventsInjection(t *testing.T) {
	cmd, err := buildPowerShellAuthenticodeCommand(`C:\Users\O'Brien\zqk-migrate.exe`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(cmd, `-LiteralPath 'C:\Users\O''Brien\zqk-migrate.exe'`) {
		t.Fatalf("expected single quote doubled in -LiteralPath, got %q", cmd)
	}

	for _, bad := range []string{"", "   ", "a\nb", "a\rb", "a\x00b"} {
		if _, err := buildPowerShellAuthenticodeCommand(bad); err == nil {
			t.Errorf("expected error for invalid binaryPath %q", bad)
		}
	}
}

func TestVerifyTrustedGPGKey_RejectsSubstringAndEmptyTrustedSigners(t *testing.T) {
	gpgOut := "Primary key fingerprint: ABCD 1234 EF56 7890 ABCD 1234 EF56 7890 ABCD 1234\n"

	dEmpty := &BinaryDetector{trustedSigners: []string{"", "   "}}
	if err := dEmpty.verifyTrustedGPGKey(gpgOut); err == nil {
		t.Fatal("expected error when trustedSigners only contains empty strings")
	}

	dSub := &BinaryDetector{trustedSigners: []string{"ABCD"}}
	if err := dSub.verifyTrustedGPGKey(gpgOut); err == nil {
		t.Fatal("expected error for partial substring fingerprint match")
	}

	dExact := &BinaryDetector{trustedSigners: []string{"abcd1234ef567890abcd1234ef567890abcd1234"}}
	if err := dExact.verifyTrustedGPGKey(gpgOut); err != nil {
		t.Fatalf("expected exact case-insensitive fingerprint match to succeed, got %v", err)
	}

	if dEmpty.isTrustedSigner("Authority=Developer ID") {
		t.Fatal("expected empty trustedSigners to reject macOS signer")
	}
	if dEmpty.isTrustedWindowsSigner("Valid Signer") {
		t.Fatal("expected empty trustedSigners to reject Windows signer")
	}
}

func TestVerifyBinaryIntegrity_AndManifestNilGuards(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "zqk-migrate")
	if err := fileutil.WriteFile(binPath, []byte("binary-content"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	hash, err := GetBinaryHash(binPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := VerifyBinaryIntegrity(binPath, ""); err == nil {
		t.Fatal("expected error for empty expectedHash")
	}
	if err := VerifyBinaryIntegrity(binPath, "  "+strings.ToUpper(hash)+"  "); err != nil {
		t.Fatalf("expected trimmed uppercase hash to match, got %v", err)
	}

	if err := SaveBinaryManifest(nil, filepath.Join(tmpDir, "m.yaml")); err == nil {
		t.Fatal("expected error for nil manifest in SaveBinaryManifest")
	}
	if err := VerifyBinaryAgainstManifest(binPath, nil); err == nil {
		t.Fatal("expected error for nil manifest in VerifyBinaryAgainstManifest")
	}
	if err := VerifyCompatibility(nil); err != nil {
		t.Fatalf("expected nil compat to succeed, got %v", err)
	}

	var nilManifest *BinaryManifest
	if nilManifest.GetEntryForPlatform("darwin", "arm64") != nil {
		t.Fatal("expected nil entry from nil manifest")
	}
	nilManifest.UpdateEntry(&BinaryManifestEntry{Platform: "darwin/arm64"})
}
