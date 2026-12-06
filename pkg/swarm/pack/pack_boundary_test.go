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
	"gopkg.in/yaml.v3"
)

func TestStripIntegrityFromNode(t *testing.T) {
	t.Parallel()

	// Nil node is a safe no-op.
	stripIntegrityFromNode(nil)

	raw := `name: sample
version: 1.0.0
integrity:
  algorithm: ed25519
  content_digest: sha256:abc
description: keep me
`
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal yaml: %v", err)
	}

	stripIntegrityFromNode(&doc)

	out, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatalf("marshal stripped yaml: %v", err)
	}
	if strings.Contains(string(out), "integrity:") {
		t.Fatalf("expected integrity key removed, got:\n%s", string(out))
	}
	if !strings.Contains(string(out), "description: keep me") {
		t.Fatalf("expected sibling keys preserved, got:\n%s", string(out))
	}
}

func TestParseSemVer_BoundaryCases(t *testing.T) {
	t.Parallel()

	sv, err := ParseSemVer("2.10.3-rc.1+build.42")
	if err != nil {
		t.Fatalf("ParseSemVer valid failed: %v", err)
	}
	if sv.Major != 2 || sv.Minor != 10 || sv.Patch != 3 || sv.Prerelease != "rc.1" || sv.Build != "build.42" || sv.String() != "2.10.3-rc.1+build.42" {
		t.Fatalf("unexpected SemVer parsed: %+v", sv)
	}

	invalid := []string{"", "v1.0.0", "1.0", "01.2.3", "latest", "1.2.3-"}
	for _, v := range invalid {
		if _, err := ParseSemVer(v); !errors.Is(err, ErrInvalidHolonSemVer) {
			t.Fatalf("ParseSemVer(%q) err = %v, want ErrInvalidHolonSemVer", v, err)
		}
	}
}

func TestValidateManifest_And_LoadManifestFile_Errors(t *testing.T) {
	t.Parallel()

	if _, err := LoadManifestFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected error for missing manifest file")
	}

	if _, err := ParseManifest([]byte(":::invalid: [yaml")); err == nil {
		t.Fatal("expected parse error for malformed YAML")
	}

	validAgent := []AgentConfig{{Name: "Builder", Role: "engineer"}}

	cases := []struct {
		name string
		pkg  SwarmPackage
	}{
		{name: "blank_name", pkg: SwarmPackage{Version: "1.0.0", Description: "d", Agents: validAgent}},
		{name: "blank_version", pkg: SwarmPackage{Name: "p", Description: "d", Agents: validAgent}},
		{name: "bad_semver", pkg: SwarmPackage{Name: "p", Version: "v1.0", Description: "d", Agents: validAgent}},
		{name: "blank_description", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Agents: validAgent}},
		{name: "no_agents_or_team", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d"}},
		{name: "agent_blank_name", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d", Agents: []AgentConfig{{Role: "eng"}}}},
		{name: "agent_blank_role", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d", Agents: []AgentConfig{{Name: "a"}}}},
		{name: "bad_cell_type", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d", TeamConfiguration: &TeamConfiguration{CellType: "liver"}}},
		{name: "membrane_blank_path", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d", Agents: validAgent, Membranes: []MembraneRule{{Mode: "read_only"}}}},
		{name: "membrane_bad_mode", pkg: SwarmPackage{Name: "p", Version: "1.0.0", Description: "d", Agents: validAgent, Membranes: []MembraneRule{{Path: "src/", Mode: "write_all"}}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateManifest(&tc.pkg); err == nil {
				t.Fatalf("ValidateManifest(%s) expected error, got nil", tc.name)
			}
		})
	}
}

func TestEnsureSampleSwarm_And_DraftSwarmManifestYAML(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "swarm.yaml")
	if err := EnsureSampleSwarm(dest); err != nil {
		t.Fatalf("EnsureSampleSwarm create failed: %v", err)
	}
	pkg, err := LoadManifestFile(dest)
	if err != nil {
		t.Fatalf("LoadManifestFile sample failed: %v", err)
	}
	if pkg.Name != "sample-refactor-swarm" {
		t.Fatalf("unexpected sample name: %q", pkg.Name)
	}

	// Second call is idempotent when file already exists.
	if err := EnsureSampleSwarm(dest); err != nil {
		t.Fatalf("EnsureSampleSwarm existing failed: %v", err)
	}

	// DraftSwarmManifestYAML with invalid version fails.
	if _, err := DraftSwarmManifestYAML(SwarmDraftOptions{Version: "not-semver"}); err == nil {
		t.Fatal("expected error for invalid draft version")
	}

	// DraftSwarmManifestYAML with invalid cell type fails ValidateManifest.
	if _, err := DraftSwarmManifestYAML(SwarmDraftOptions{CellType: "invalid-cell"}); err == nil {
		t.Fatal("expected error for invalid cell type")
	}

	// DraftSwarmManifestYAML with TeamRef + Goal options succeeds and round-trips.
	raw, err := DraftSwarmManifestYAML(SwarmDraftOptions{
		TeamRef:         "TEAM-CORE-001",
		GoalMetric:      "coverage",
		GoalTarget:      "95",
		GoalDescription: "Lift coverage",
	})
	if err != nil {
		t.Fatalf("DraftSwarmManifestYAML with TeamRef failed: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest draft failed: %v", err)
	}
	if parsed.TeamConfigurationRef != "TEAM-CORE-001" || parsed.Goal == nil || parsed.Goal.Metric != "coverage" {
		t.Fatalf("unexpected parsed draft: %+v", parsed)
	}
}

func TestSealAndVerifyPackIntegrity_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate second key: %v", err)
	}

	emptyDir := t.TempDir()
	if _, err := ComputePackDigest(emptyDir); err == nil {
		t.Fatal("expected error for missing swarm.yaml in ComputePackDigest")
	}
	if _, err := SealPack(emptyDir, priv, "signer-1"); err == nil {
		t.Fatal("expected error for missing swarm.yaml in SealPack")
	}
	if _, err := VerifyPackIntegrity(emptyDir, pub); err == nil {
		t.Fatal("expected error for missing swarm.yaml in VerifyPackIntegrity")
	}

	packDir := t.TempDir()
	manifestPath := filepath.Join(packDir, "swarm.yaml")
	if err := EnsureSampleSwarm(manifestPath); err != nil {
		t.Fatalf("EnsureSampleSwarm: %v", err)
	}
	// Hidden dir and dotfile should be skipped by ComputePackDigest; regular extra file hashed.
	if err := fileutil.MkdirAll(filepath.Join(packDir, ".hidden"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hidden: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, ".hidden", "skip.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write hidden file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, ".dotfile"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write dotfile: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, "extra.md"), []byte("hello"), paths.FilePerm644); err != nil {
		t.Fatalf("write extra.md: %v", err)
	}

	// Unsealed pack fails with ErrUnsealedPack.
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrUnsealedPack) {
		t.Fatalf("VerifyPackIntegrity unsealed = %v, want ErrUnsealedPack", err)
	}

	// Seal and verify valid pack.
	if _, err := SealPack(packDir, priv, "signer-1"); err != nil {
		t.Fatalf("SealPack: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); err != nil {
		t.Fatalf("VerifyPackIntegrity sealed failed: %v", err)
	}

	// Wrong public key fails with ErrInvalidSignature.
	if _, err := VerifyPackIntegrity(packDir, otherPub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyPackIntegrity wrong pubkey = %v, want ErrInvalidSignature", err)
	}

	// Corrupt hex signature fails with ErrInvalidSignature.
	pkg, err := LoadManifestFile(manifestPath)
	if err != nil {
		t.Fatalf("load sealed manifest: %v", err)
	}
	origSig := pkg.Integrity.Signature
	pkg.Integrity.Signature = "not-valid-hex!!"
	raw, _ := yaml.Marshal(pkg)
	if err := fileutil.WriteFile(manifestPath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("write bad hex manifest: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyPackIntegrity bad hex = %v, want ErrInvalidSignature", err)
	}

	// Unsupported algorithm fails with ErrUnsupportedAlgorithm.
	pkg.Integrity.Signature = origSig
	pkg.Integrity.Algorithm = "rsa-sha256"
	raw, _ = yaml.Marshal(pkg)
	if err := fileutil.WriteFile(manifestPath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("write bad algo manifest: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Fatalf("VerifyPackIntegrity bad algo = %v, want ErrUnsupportedAlgorithm", err)
	}

	// Tampering with extra.md fails with ErrDigestMismatch.
	pkg.Integrity.Algorithm = "ed25519"
	raw, _ = yaml.Marshal(pkg)
	if err := fileutil.WriteFile(manifestPath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("restore algo manifest: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, "extra.md"), []byte("tampered"), paths.FilePerm644); err != nil {
		t.Fatalf("tamper extra.md: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("VerifyPackIntegrity tampered = %v, want ErrDigestMismatch", err)
	}
}
