package pack

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseSemVer_IntegerOverflowBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		version string
		wantMsg string
	}{
		{
			name:    "major_overflow",
			version: "999999999999999999999999999999.0.0",
			wantMsg: "invalid major version",
		},
		{
			name:    "minor_overflow",
			version: "1.999999999999999999999999999999.0",
			wantMsg: "invalid minor version",
		},
		{
			name:    "patch_overflow",
			version: "1.2.999999999999999999999999999999",
			wantMsg: "invalid patch version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseSemVer(tc.version)
			if !errors.Is(err, ErrInvalidHolonSemVer) {
				t.Fatalf("ParseSemVer(%q) err = %v, want ErrInvalidHolonSemVer", tc.version, err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("ParseSemVer(%q) err = %q, want substring %q", tc.version, err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestEncodeAndValidateDraftManifest_RoundTripValidationFailure(t *testing.T) {
	t.Parallel()

	_, err := encodeAndValidateDraftManifest(&SwarmPackage{
		Name: "incomplete-manifest",
	})
	if err == nil {
		t.Fatal("expected roundtrip validation error for incomplete manifest")
	}
	if !strings.Contains(err.Error(), "failed roundtrip validation") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func newMinimalSwarmPackDir(t *testing.T) string {
	t.Helper()
	packDir := t.TempDir()
	writeMinimalValidSwarmPack(t, packDir)
	return packDir
}

func TestComputePackDigest_ManifestSymlinkAndWalkBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("invalid_manifest_fails_digest", func(t *testing.T) {
		t.Parallel()
		packDir := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(packDir, "swarm.yaml"), []byte("name: \"\"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write invalid swarm.yaml: %v", err)
		}
		_, err := ComputePackDigest(packDir)
		if err == nil || !strings.Contains(err.Error(), "failed to load manifest for digest") {
			t.Fatalf("expected manifest load error, got %v", err)
		}
	})

	t.Run("dangling_symlink_fails_digest", func(t *testing.T) {
		t.Parallel()
		packDir := newMinimalSwarmPackDir(t)
		if err := fileutil.Symlink("nonexistent-target.txt", filepath.Join(packDir, "dangling.txt")); err != nil {
			t.Fatalf("create dangling symlink: %v", err)
		}
		_, err := ComputePackDigest(packDir)
		if err == nil || !strings.Contains(err.Error(), "cannot resolve symlink") {
			t.Fatalf("expected symlink resolution error, got %v", err)
		}
	})

	t.Run("symlink_to_internal_directory_fails_read", func(t *testing.T) {
		t.Parallel()
		packDir := newMinimalSwarmPackDir(t)
		subDir := filepath.Join(packDir, "nested")
		if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir nested: %v", err)
		}
		if err := fileutil.Symlink(subDir, filepath.Join(packDir, "dir-link")); err != nil {
			t.Fatalf("create internal dir symlink: %v", err)
		}
		_, err := ComputePackDigest(packDir)
		if err == nil || !strings.Contains(err.Error(), "failed to walk pack directory for digest") {
			t.Fatalf("expected walk read error for symlinked directory, got %v", err)
		}
	})
}

func TestSealAndVerifyPack_DigestErrorBoundaries(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}

	t.Run("seal_fails_when_digest_fails", func(t *testing.T) {
		t.Parallel()
		packDir := newMinimalSwarmPackDir(t)
		if err := fileutil.Symlink("missing-target", filepath.Join(packDir, "broken-link")); err != nil {
			t.Fatalf("create broken symlink: %v", err)
		}
		_, sealErr := SealPack(packDir, priv, "signer-boundary")
		if sealErr == nil || !strings.Contains(sealErr.Error(), "failed to compute pack digest") {
			t.Fatalf("expected digest failure in SealPack, got %v", sealErr)
		}
	})

	t.Run("verify_fails_when_digest_fails", func(t *testing.T) {
		t.Parallel()
		packDir := newMinimalSwarmPackDir(t)
		if _, sealErr := SealPack(packDir, priv, "signer-boundary"); sealErr != nil {
			t.Fatalf("SealPack: %v", sealErr)
		}
		if err := fileutil.Symlink("missing-target", filepath.Join(packDir, "broken-after-seal")); err != nil {
			t.Fatalf("create broken symlink: %v", err)
		}
		_, verifyErr := VerifyPackIntegrity(packDir, pub)
		if verifyErr == nil || !strings.Contains(verifyErr.Error(), "failed to compute pack digest during verification") {
			t.Fatalf("expected digest failure in VerifyPackIntegrity, got %v", verifyErr)
		}
	})
}
