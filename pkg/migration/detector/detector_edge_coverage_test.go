package detector

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm700); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

func TestBinaryDetector_VerifyIntegrity_VersionAndManifestPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake scripts require unix")
	}

	fakeBinDir := t.TempDir()
	// Provide fake codesign (macOS) and gpg (Linux) so verifyCodeSignature succeeds deterministically.
	writeExecutableScript(t, fakeBinDir, "codesign", "#!/bin/sh\necho \"Authority=Developer ID Application: ZQK\"\nexit 0\n")
	writeExecutableScript(t, fakeBinDir, "gpg", "#!/bin/sh\necho \"Good signature\"\necho \"Primary key fingerprint: DEAD BEEF\"\nexit 0\n")
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	binDir := t.TempDir()
	binPath := writeExecutableScript(t, binDir, "zqk-migrate", "#!/bin/sh\necho \"zqk-migrate version 1.2.3\"\n")
	if runtime.GOOS == "linux" {
		if err := fileutil.WriteFile(binPath+".sig", []byte("sig"), paths.FilePerm644); err != nil {
			t.Fatalf("write sig: %v", err)
		}
	}

	hash, err := GetBinaryHash(binPath)
	if err != nil {
		t.Fatalf("GetBinaryHash: %v", err)
	}

	// 1. Expected version match (no manifest in temp cwd).
	workDir := t.TempDir()
	t.Chdir(workDir)
	d := NewBinaryDetector().
		WithExpectedHash(hash).
		WithExpectedVersion("1.2.3").
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"})
	if err := d.VerifyIntegrity(binPath); err != nil {
		t.Fatalf("VerifyIntegrity expected match failed: %v", err)
	}

	// 2. Expected version mismatch.
	dMismatch := NewBinaryDetector().
		WithExpectedVersion("9.9.9").
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"})
	if err := dMismatch.VerifyIntegrity(binPath); err == nil {
		t.Fatal("expected version mismatch error")
	}

	// 3. Version constraint match and mismatch.
	dConstraint, err := NewBinaryDetector().
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"}).
		WithVersionConstraint(">=1.0.0 <2.0.0")
	if err != nil {
		t.Fatalf("WithVersionConstraint: %v", err)
	}
	if err := dConstraint.VerifyIntegrity(binPath); err != nil {
		t.Fatalf("VerifyIntegrity constraint match failed: %v", err)
	}

	dBadConstraint, err := NewBinaryDetector().
		WithTrustedSigners([]string{"Developer ID Application: ZQK", "DEADBEEF"}).
		WithVersionConstraint(">=2.0.0")
	if err != nil {
		t.Fatalf("WithVersionConstraint: %v", err)
	}
	if err := dBadConstraint.VerifyIntegrity(binPath); err == nil {
		t.Fatal("expected constraint mismatch error")
	}

	// 4. Manifest present with mismatched hash fails VerifyIntegrity.
	manifest := &BinaryManifest{
		Version:   "1.0",
		Algorithm: "sha256",
		Entries: []BinaryManifestEntry{
			{
				Binary:   "zqk-migrate",
				Version:  "1.2.3",
				Platform: runtime.GOOS + "/" + runtime.GOARCH,
				Hash:     "0000000000000000000000000000000000000000000000000000000000000000",
			},
		},
	}
	if err := SaveBinaryManifest(manifest, ""); err != nil {
		t.Fatalf("SaveBinaryManifest default path: %v", err)
	}
	if err := d.VerifyIntegrity(binPath); err == nil {
		t.Fatal("expected manifest mismatch error in VerifyIntegrity")
	}
}

func TestBinaryDetector_VerifyLinuxAndWindowsSignatures_FakeTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake scripts require unix")
	}

	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "tool")
	if err := fileutil.WriteFile(binPath, []byte("bin"), paths.FilePerm700); err != nil {
		t.Fatalf("write bin: %v", err)
	}
	if err := fileutil.WriteFile(binPath+".sig", []byte("sig"), paths.FilePerm644); err != nil {
		t.Fatalf("write sig: %v", err)
	}

	// Fake gpg: Good signature + trusted fingerprint.
	gpgDir := t.TempDir()
	writeExecutableScript(t, gpgDir, "gpg", "#!/bin/sh\necho \"Good signature\"\necho \"Primary key fingerprint: ABCD 1234\"\nexit 0\n")
	t.Setenv("PATH", gpgDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d := NewBinaryDetector().WithTrustedSigners([]string{"ABCD1234"})
	if err := d.verifyLinuxSignature(binPath); err != nil {
		t.Fatalf("verifyLinuxSignature trusted failed: %v", err)
	}

	// Untrusted fingerprint.
	dUntrusted := NewBinaryDetector().WithTrustedSigners([]string{"OTHERKEY"})
	if err := dUntrusted.verifyLinuxSignature(binPath); err == nil {
		t.Fatal("expected untrusted GPG key error")
	}

	// Bad signature output.
	gpgBadDir := t.TempDir()
	writeExecutableScript(t, gpgBadDir, "gpg", "#!/bin/sh\necho \"BAD signature\"\nexit 0\n")
	t.Setenv("PATH", gpgBadDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := d.verifyLinuxSignature(binPath); err == nil {
		t.Fatal("expected invalid GPG signature error")
	}

	// Fake powershell: Valid + trusted, Valid + untrusted, Invalid.
	psDir := t.TempDir()
	writeExecutableScript(t, psDir, "powershell", "#!/bin/sh\necho \"Status: Valid Signer: ZQK-SIGNER\"\nexit 0\n")
	t.Setenv("PATH", psDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dWin := NewBinaryDetector().WithTrustedSigners([]string{"ZQK-SIGNER"})
	if err := dWin.verifyWindowsSignature(binPath); err != nil {
		t.Fatalf("verifyWindowsSignature trusted failed: %v", err)
	}
	if err := NewBinaryDetector().WithTrustedSigners([]string{"OTHER"}).verifyWindowsSignature(binPath); err == nil {
		t.Fatal("expected untrusted windows signer error")
	}
	psInvalidDir := t.TempDir()
	writeExecutableScript(t, psInvalidDir, "powershell", "#!/bin/sh\necho \"Status: NotSigned\"\nexit 0\n")
	t.Setenv("PATH", psInvalidDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := dWin.verifyWindowsSignature(binPath); err == nil {
		t.Fatal("expected invalid windows signature error")
	}
}

func TestManifest_SaveLoadAndGetBinaryHashEdges(t *testing.T) {
	// GetBinaryHash on a directory triggers io.Copy read error.
	if _, err := GetBinaryHash(t.TempDir()); err == nil {
		t.Fatal("expected error hashing directory")
	}

	// SaveBinaryManifest fails when parent directory path is an existing regular file.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := SaveBinaryManifest(&BinaryManifest{Version: "1.0"}, filepath.Join(blocker, "manifest.yaml")); err == nil {
		t.Fatal("expected SaveBinaryManifest MkdirAll error")
	}

	// LoadBinaryManifest with empty path reads default path under cwd.
	workDir := t.TempDir()
	t.Chdir(workDir)
	if _, err := LoadBinaryManifest(""); err == nil {
		t.Fatal("expected LoadBinaryManifest error when default manifest missing")
	}

	// findGoMod returns empty when no go.mod exists in temp hierarchy.
	if got := findGoMod(); got != "" {
		t.Fatalf("expected empty findGoMod in temp dir, got %q", got)
	}
}
