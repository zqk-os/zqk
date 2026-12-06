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

func TestParseManifestAndLoadManifestFile_Errors(t *testing.T) {
	if _, err := ParseManifest([]byte(":::invalid: [yaml")); err == nil {
		t.Fatal("expected YAML unmarshal error")
	}
	if _, err := LoadManifestFile(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected read error for missing manifest file")
	}
}

func TestValidateManifest_AllBoundaryBranches(t *testing.T) {
	base := func() *SwarmPackage {
		return &SwarmPackage{
			Name:        "edge-swarm",
			Version:     "1.2.3",
			Description: "Edge validation swarm",
			Agents: []AgentConfig{
				{Name: "Builder", Role: "engineer"},
			},
		}
	}

	cases := []struct {
		name    string
		mutate  func(*SwarmPackage)
		wantErr string
	}{
		{
			name:    "blank name",
			mutate:  func(p *SwarmPackage) { p.Name = "   " },
			wantErr: "name is required",
		},
		{
			name:    "blank version",
			mutate:  func(p *SwarmPackage) { p.Version = "" },
			wantErr: "version is required",
		},
		{
			name:    "invalid semver",
			mutate:  func(p *SwarmPackage) { p.Version = "v1.0.0" },
			wantErr: "version invalid",
		},
		{
			name:    "blank description",
			mutate:  func(p *SwarmPackage) { p.Description = " " },
			wantErr: "description is required",
		},
		{
			name: "missing agents and team config",
			mutate: func(p *SwarmPackage) {
				p.Agents = nil
				p.TeamConfigurationRef = ""
				p.TeamConfiguration = nil
			},
			wantErr: "must define either agents",
		},
		{
			name: "agent missing name",
			mutate: func(p *SwarmPackage) {
				p.Agents = []AgentConfig{{Name: "", Role: "engineer"}}
			},
			wantErr: "agent[0] name is required",
		},
		{
			name: "agent missing role",
			mutate: func(p *SwarmPackage) {
				p.Agents = []AgentConfig{{Name: "Builder", Role: ""}}
			},
			wantErr: "agent[0] role is required",
		},
		{
			name: "invalid team cell_type",
			mutate: func(p *SwarmPackage) {
				p.Agents = nil
				p.TeamConfiguration = &TeamConfiguration{CellType: "liver"}
			},
			wantErr: "invalid team_configuration cell_type",
		},
		{
			name: "membrane missing path",
			mutate: func(p *SwarmPackage) {
				p.Membranes = []MembraneRule{{Path: "", Mode: "read_only"}}
			},
			wantErr: "membrane[0] path is required",
		},
		{
			name: "membrane invalid mode",
			mutate: func(p *SwarmPackage) {
				p.Membranes = []MembraneRule{{Path: ".zqk/process/", Mode: "allow_all"}}
			},
			wantErr: "invalid mode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkg := base()
			tc.mutate(pkg)
			err := ValidateManifest(pkg)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateManifest() err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestEnsureSampleSwarm_IdempotentAndCreate(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "swarm.yaml")
	if err := EnsureSampleSwarm(dest); err != nil {
		t.Fatalf("first EnsureSampleSwarm failed: %v", err)
	}
	// Overwrite with sentinel to confirm second call is a no-op when file exists.
	sentinel := []byte("sentinel-keep")
	if err := fileutil.WriteFile(dest, sentinel, paths.FilePerm644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	if err := EnsureSampleSwarm(dest); err != nil {
		t.Fatalf("second EnsureSampleSwarm failed: %v", err)
	}
	got, err := fileutil.ReadFile(dest)
	if err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if string(got) != string(sentinel) {
		t.Fatalf("EnsureSampleSwarm overwrote existing file: got %q", string(got))
	}
}

func TestDraftSwarmManifestYAML_AllOptionModesAndErrors(t *testing.T) {
	if _, err := DraftSwarmManifestYAML(SwarmDraftOptions{Version: "not-semver"}); err == nil {
		t.Fatal("expected invalid semver error")
	}
	if _, err := DraftSwarmManifestYAML(SwarmDraftOptions{CellType: "invalid-cell"}); err == nil {
		t.Fatal("expected invalid cell_type validation error")
	}

	// Default options -> ad-hoc agents
	rawDefault, err := DraftSwarmManifestYAML(SwarmDraftOptions{})
	if err != nil {
		t.Fatalf("default draft failed: %v", err)
	}
	pkgDefault, err := ParseManifest(rawDefault)
	if err != nil || pkgDefault.Name != "custom-swarm" || len(pkgDefault.Agents) != 2 {
		t.Fatalf("unexpected default draft: pkg=%+v err=%v", pkgDefault, err)
	}

	// CellType + Goal options
	rawCell, err := DraftSwarmManifestYAML(SwarmDraftOptions{
		Name:            "neuron-pack",
		Version:         "2.0.0-alpha.1+build.7",
		Description:     "Neuron cell swarm",
		Author:          "tester",
		License:         "MIT",
		CellType:        "NEURON",
		GoalMetric:      "coverage",
		GoalTarget:      "95%",
		GoalDescription: "Lift statement coverage",
	})
	if err != nil {
		t.Fatalf("cell draft failed: %v", err)
	}
	pkgCell, err := ParseManifest(rawCell)
	if err != nil {
		t.Fatalf("parse cell draft failed: %v", err)
	}
	if pkgCell.TeamConfiguration == nil || pkgCell.TeamConfiguration.CellType != "neuron" {
		t.Fatalf("expected neuron team config, got %+v", pkgCell.TeamConfiguration)
	}
	if pkgCell.Goal == nil || pkgCell.Goal.Metric != "coverage" || pkgCell.Goal.Target != "95%" {
		t.Fatalf("expected goal config, got %+v", pkgCell.Goal)
	}

	// TeamRef option
	rawRef, err := DraftSwarmManifestYAML(SwarmDraftOptions{
		Name:    "ref-pack",
		TeamRef: "TMC-DEFAULT-001",
	})
	if err != nil {
		t.Fatalf("team ref draft failed: %v", err)
	}
	pkgRef, err := ParseManifest(rawRef)
	if err != nil || pkgRef.TeamConfigurationRef != "TMC-DEFAULT-001" {
		t.Fatalf("unexpected team ref draft: pkg=%+v err=%v", pkgRef, err)
	}
}

func TestStripIntegrityFromNode_DocumentAndMapping(t *testing.T) {
	// Nil safety
	stripIntegrityFromNode(nil)

	input := "name: demo\nintegrity:\n  algorithm: ed25519\nversion: 1.0.0\n"
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(input), &doc); err != nil {
		t.Fatalf("unmarshal node: %v", err)
	}
	stripIntegrityFromNode(&doc)

	out, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatalf("marshal stripped node: %v", err)
	}
	if strings.Contains(string(out), "integrity") {
		t.Fatalf("expected integrity key to be stripped, got:\n%s", string(out))
	}
	if !strings.Contains(string(out), "name: demo") || !strings.Contains(string(out), "version: 1.0.0") {
		t.Fatalf("expected sibling keys preserved, got:\n%s", string(out))
	}
}

func TestComputeDigestSealAndVerify_EdgeCases(t *testing.T) {
	emptyDir := t.TempDir()
	if _, err := ComputePackDigest(emptyDir); err == nil {
		t.Fatal("expected error when swarm.yaml is missing")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if _, err := SealPack(emptyDir, priv, "signer-1"); err == nil {
		t.Fatal("expected SealPack error when manifest is missing")
	}
	if _, err := VerifyPackIntegrity(emptyDir, pub); err == nil {
		t.Fatal("expected VerifyPackIntegrity error when manifest is missing")
	}

	// Build a valid pack with hidden dirs/files and nested regular files.
	packDir := t.TempDir()
	if err := EnsureSampleSwarm(filepath.Join(packDir, "swarm.yaml")); err != nil {
		t.Fatalf("EnsureSampleSwarm: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(packDir, ".hidden_dir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hidden: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, ".hidden_dir", "ignored.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write hidden dir file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, ".dotfile"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write dotfile: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(packDir, "templates"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir templates: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, "templates", "b.md"), []byte("beta"), paths.FilePerm644); err != nil {
		t.Fatalf("write b.md: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(packDir, "templates", "a.md"), []byte("alpha"), paths.FilePerm644); err != nil {
		t.Fatalf("write a.md: %v", err)
	}

	// Unsealed verification fails with ErrUnsealedPack
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrUnsealedPack) {
		t.Fatalf("expected ErrUnsealedPack, got %v", err)
	}

	// Seal and verify with pubKey and with empty pubKey (digest-only check)
	if _, err := SealPack(packDir, priv, "signer-edge"); err != nil {
		t.Fatalf("SealPack: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, nil); err != nil {
		t.Fatalf("VerifyPackIntegrity(nil pubKey): %v", err)
	}

	// Corrupt algorithm -> ErrUnsupportedAlgorithm
	manifestPath := filepath.Join(packDir, "swarm.yaml")
	pkg, err := LoadManifestFile(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifestFile: %v", err)
	}
	pkg.Integrity.Algorithm = "rsa"
	rawAlgo, _ := yaml.Marshal(pkg)
	if err := fileutil.WriteFile(manifestPath, rawAlgo, paths.FilePerm644); err != nil {
		t.Fatalf("write algo manifest: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm, got %v", err)
	}

	// Corrupt hex signature -> ErrInvalidSignature
	pkg.Integrity.Algorithm = "ed25519"
	pkg.Integrity.Signature = "not-valid-hex!!!"
	rawSig, _ := yaml.Marshal(pkg)
	if err := fileutil.WriteFile(manifestPath, rawSig, paths.FilePerm644); err != nil {
		t.Fatalf("write bad hex sig manifest: %v", err)
	}
	if _, err := VerifyPackIntegrity(packDir, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad hex, got %v", err)
	}

	// Invalid manifest YAML in ComputePackDigest
	badDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badDir, "swarm.yaml"), []byte("name: only-name\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid manifest: %v", err)
	}
	if _, err := ComputePackDigest(badDir); err == nil {
		t.Fatal("expected ComputePackDigest error on invalid manifest")
	}
}

func TestParseSemVer_OverflowAndString(t *testing.T) {
	huge := "999999999999999999999999999999"
	for _, v := range []string{
		huge + ".0.0",
		"0." + huge + ".0",
		"0.0." + huge,
	} {
		if _, err := ParseSemVer(v); !errors.Is(err, ErrInvalidHolonSemVer) {
			t.Fatalf("ParseSemVer(%q) err = %v, want ErrInvalidHolonSemVer", v, err)
		}
	}

	sv, err := ParseSemVer("1.2.3-rc.1+sha.abc")
	if err != nil {
		t.Fatalf("ParseSemVer valid: %v", err)
	}
	if sv.String() != "1.2.3-rc.1+sha.abc" {
		t.Fatalf("String() = %q", sv.String())
	}
}
