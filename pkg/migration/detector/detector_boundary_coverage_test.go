package detector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeBoundaryScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm700); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

func TestBinaryDetector_VerifyIntegrity_ErrorBoundaries(t *testing.T) {
	fakeBinDir := t.TempDir()
	writeBoundaryScript(t, fakeBinDir, "codesign", "#!/bin/sh\necho \"Authority=Developer ID Application: ZQK\"\nexit 0\n")
	writeBoundaryScript(t, fakeBinDir, "gpg", "#!/bin/sh\necho \"Good signature\"\necho \"Primary key fingerprint: DEAD BEEF\"\nexit 0\n")
	t.Setenv("PATH", fakeBinDir+string(filepath.ListSeparator)+os.Getenv("PATH"))

	binDir := t.TempDir()
	failingVerBin := writeBoundaryScript(t, binDir, "zqk-migrate", "#!/bin/sh\nexit 1\n")
	if err := fileutil.WriteFile(failingVerBin+".sig", []byte("sig"), paths.FilePerm644); err != nil {
		t.Fatalf("write sig: %v", err)
	}

	// 1. Expected hash mismatch triggers VerifyBinaryIntegrity error branch.
	dHash := NewBinaryDetector().
		WithExpectedHash("0000000000000000000000000000000000000000000000000000000000000000").
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"})
	if err := dHash.VerifyIntegrity(failingVerBin); err == nil || !strings.Contains(err.Error(), "hash verification failed") {
		t.Fatalf("expected hash verification error, got %v", err)
	}

	// 2. Expected version set, but GetVersion returns error.
	dExpVer := NewBinaryDetector().
		WithExpectedVersion("1.0.0").
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"})
	if err := dExpVer.VerifyIntegrity(failingVerBin); err == nil || !strings.Contains(err.Error(), "failed to get version") {
		t.Fatalf("expected GetVersion failure for expectedVersion, got %v", err)
	}

	// 3. Version constraint set, but GetVersion returns error.
	dConstr, err := NewBinaryDetector().
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"}).
		WithVersionConstraint(">=1.0.0")
	if err != nil {
		t.Fatalf("WithVersionConstraint: %v", err)
	}
	if err := dConstr.VerifyIntegrity(failingVerBin); err == nil || !strings.Contains(err.Error(), "failed to get version") {
		t.Fatalf("expected GetVersion failure for versionConstraint, got %v", err)
	}
}

func TestBinaryDetector_VerifyMacOSSignature_StepFailures(t *testing.T) {
	binDir := t.TempDir()
	binPath := writeBoundaryScript(t, binDir, "zqk-migrate", "#!/bin/sh\necho ok\n")
	d := NewBinaryDetector().WithTrustedSigners([]string{"Developer ID Application: ZQK"})

	// 1. Strict deep verification fails while initial verify passes.
	strictFailDir := t.TempDir()
	writeBoundaryScript(t, strictFailDir, "codesign", "#!/bin/sh\nif [ \"$2\" = \"--deep\" ]; then exit 1; fi\nexit 0\n")
	t.Setenv("PATH", strictFailDir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	if err := d.verifyMacOSSignature(binPath); err == nil || !strings.Contains(err.Error(), "strict code signature verification failed") {
		t.Fatalf("expected strict verification failure, got %v", err)
	}

	// 2. Identity inspection (-d -vvv) fails while both verify calls pass.
	idFailDir := t.TempDir()
	writeBoundaryScript(t, idFailDir, "codesign", "#!/bin/sh\nif [ \"$1\" = \"-d\" ]; then exit 1; fi\nexit 0\n")
	t.Setenv("PATH", idFailDir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	if err := d.verifyMacOSSignature(binPath); err == nil || !strings.Contains(err.Error(), "failed to get signer identity") {
		t.Fatalf("expected signer identity failure, got %v", err)
	}

	// 3. Full success path on any OS (including Linux) via fake codesign.
	passDir := t.TempDir()
	writeBoundaryScript(t, passDir, "codesign", "#!/bin/sh\nif [ \"$1\" = \"-d\" ]; then echo \"Authority=Developer ID Application: ZQK\"; fi\nexit 0\n")
	t.Setenv("PATH", passDir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	if err := d.verifyMacOSSignature(binPath); err != nil {
		t.Fatalf("expected verifyMacOSSignature pass, got %v", err)
	}
}

func TestBinaryDetector_NilReceiversWindowsPathAndMissingGoMod(t *testing.T) {
	var nilDetector *BinaryDetector
	if nilDetector.isTrustedSigner("Developer ID Application: ZQK") {
		t.Fatal("expected nil detector isTrustedSigner to return false")
	}
	if err := nilDetector.verifyTrustedGPGKey("Primary key fingerprint: DEAD BEEF\n"); err == nil {
		t.Fatal("expected nil detector verifyTrustedGPGKey to return error")
	}
	if nilDetector.isTrustedWindowsSigner("ZQK-SIGNER") {
		t.Fatal("expected nil detector isTrustedWindowsSigner to return false")
	}

	// verifyWindowsSignature rejects empty or control-character binary path before spawning powershell.
	d := NewBinaryDetector().WithTrustedSigners([]string{"ZQK-SIGNER"})
	if err := d.verifyWindowsSignature(""); err == nil {
		t.Fatal("expected error for empty binaryPath in verifyWindowsSignature")
	}
	if err := d.verifyWindowsSignature("bad\npath"); err == nil {
		t.Fatal("expected error for newline binaryPath in verifyWindowsSignature")
	}

	// Default GetModuleVersion returns "go.mod not found" when cwd has no ancestor go.mod.
	emptyWorkDir := t.TempDir()
	t.Chdir(emptyWorkDir)
	if _, err := GetModuleVersion("github.com/zqk-os/zqk"); err == nil || !strings.Contains(err.Error(), "go.mod not found") {
		t.Fatalf("expected go.mod not found error, got %v", err)
	}
}
