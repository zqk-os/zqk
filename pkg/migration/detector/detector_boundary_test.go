package detector

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVersionAndConstraint_BoundaryCases(t *testing.T) {
	t.Parallel()

	v, err := ParseVersion("v1.2.3-beta.1+build.9")
	if err != nil {
		t.Fatalf("ParseVersion valid failed: %v", err)
	}
	if v.String() != "1.2.3-beta.1+build.9" {
		t.Fatalf("Version.String() = %q", v.String())
	}

	// Invalid version formats.
	for _, bad := range []string{"1", "a.2.3", "1.b.3", "1.2.c"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Fatalf("ParseVersion(%q) expected error", bad)
		}
	}

	// Compare across major, minor, patch, and prerelease.
	v100, _ := ParseVersion("1.0.0")
	v100Pre, _ := ParseVersion("1.0.0-alpha")
	v100Beta, _ := ParseVersion("1.0.0-beta")
	v101, _ := ParseVersion("1.0.1")
	v110, _ := ParseVersion("1.1.0")
	v200, _ := ParseVersion("2.0.0")

	if !v100.LessThan(v200) || !v200.GreaterThan(v100) || !v100.Equal(v100) {
		t.Fatal("major comparison failed")
	}
	if !v100.LessThan(v110) || !v110.GreaterThan(v100) {
		t.Fatal("minor comparison failed")
	}
	if !v100.LessThan(v101) || !v101.GreaterThan(v100) {
		t.Fatal("patch comparison failed")
	}
	if !v100Pre.LessThan(v100) || !v100.GreaterThan(v100Pre) || !v100Pre.LessThan(v100Beta) {
		t.Fatal("prerelease comparison failed")
	}

	// ParseVersionConstraint invalid forms.
	for _, bad := range []string{"^bad", ">=bad", "<=bad", ">bad", "<bad", "=bad", "bad"} {
		if _, err := ParseVersionConstraint(bad); err == nil {
			t.Fatalf("ParseVersionConstraint(%q) expected error", bad)
		}
	}

	// Caret, range, exact, and excluded versions.
	caret, err := ParseVersionConstraint("^1.2.0")
	if err != nil {
		t.Fatalf("ParseVersionConstraint caret: %v", err)
	}
	v120, _ := ParseVersion("1.2.0")
	if !caret.Matches(v120) || caret.Matches(v200) || caret.Matches(v100) {
		t.Fatal("caret Matches failed")
	}
	caret.ExcludeVersions = []*Version{v120}
	if caret.Matches(v120) {
		t.Fatal("expected excluded version in range to fail Matches")
	}

	exact, err := ParseVersionConstraint("=1.0.0")
	if err != nil {
		t.Fatalf("ParseVersionConstraint exact: %v", err)
	}
	if !exact.Matches(v100) || exact.Matches(v101) {
		t.Fatal("exact Matches failed")
	}
	exact.ExcludeVersions = []*Version{v100}
	if exact.Matches(v100) {
		t.Fatal("expected excluded exact version to fail Matches")
	}

	gt, err := ParseVersionConstraint(">1.0.0 <=2.0.0")
	if err != nil {
		t.Fatalf("ParseVersionConstraint > <=: %v", err)
	}
	if gt.Matches(v100) || !gt.Matches(v101) {
		t.Fatal(">1.0.0 <=2.0.0 Matches failed")
	}

	if err := VerifyVersionCompatibility("bad", caret); err == nil {
		t.Fatal("expected VerifyVersionCompatibility error for bad version")
	}
}

func TestBinaryManifest_And_CompatibilityBoundaries(t *testing.T) {
	dir := t.TempDir()

	if _, err := LoadBinaryManifest(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("expected error for missing manifest")
	}
	badPath := filepath.Join(dir, "bad.yaml")
	if err := fileutil.WriteFile(badPath, []byte(":::bad: [yaml"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad manifest: %v", err)
	}
	if _, err := LoadBinaryManifest(badPath); err == nil {
		t.Fatal("expected parse error for invalid manifest")
	}

	m := &BinaryManifest{Version: "1.0.0", Algorithm: "sha256"}
	plat := runtime.GOOS + "/" + runtime.GOARCH
	m.UpdateEntry(&BinaryManifestEntry{Binary: "zqk-migrate", Version: "1.0.0", Platform: plat, Hash: "abc"})
	m.UpdateEntry(&BinaryManifestEntry{Binary: "zqk-migrate", Version: "1.1.0", Platform: plat, Hash: "def"})
	if e := m.GetEntryForPlatform(runtime.GOOS, runtime.GOARCH); e == nil || e.Hash != "def" {
		t.Fatalf("expected updated entry hash=def, got %+v", e)
	}
	if e := m.GetEntryForPlatform("plan9", "mips"); e != nil {
		t.Fatalf("expected nil for unknown platform, got %+v", e)
	}

	savedPath := filepath.Join(dir, "nested", "manifest.yaml")
	if err := SaveBinaryManifest(m, savedPath); err != nil {
		t.Fatalf("SaveBinaryManifest failed: %v", err)
	}
	loaded, err := LoadBinaryManifest(savedPath)
	if err != nil || len(loaded.Entries) != 1 || loaded.Entries[0].Hash != "def" {
		t.Fatalf("LoadBinaryManifest round-trip failed: %+v err=%v", loaded, err)
	}

	// VerifyCLIVersion with non-dev mocked version.
	origCLI := GetCLIVersion
	defer func() { GetCLIVersion = origCLI }()

	GetCLIVersion = func() string { return "dev" }
	if err := VerifyCLIVersion(">=9.9.9"); err != nil {
		t.Fatalf("expected dev CLI version to skip check, got %v", err)
	}

	GetCLIVersion = func() string { return "1.5.0" }
	if err := VerifyCLIVersion(">=1.0.0 <2.0.0"); err != nil {
		t.Fatalf("expected 1.5.0 to match >=1.0.0 <2.0.0, got %v", err)
	}
	if err := VerifyCLIVersion(">=2.0.0"); err == nil {
		t.Fatal("expected 1.5.0 to fail >=2.0.0")
	}
	if err := VerifyCLIVersion(">=invalid"); err == nil {
		t.Fatal("expected invalid CLI constraint error")
	}
	GetCLIVersion = func() string { return "not-a-ver" }
	if err := VerifyCLIVersion(">=1.0.0"); err == nil {
		t.Fatal("expected invalid CLI version parse error")
	}

	// VerifyModuleVersion with mocked GetModuleVersion.
	origMod := GetModuleVersion
	defer func() { GetModuleVersion = origMod }()

	GetModuleVersion = func(string) (string, error) { return "1.2.3", nil }
	if err := VerifyModuleVersion("github.com/zqk-os/zqk", ">=1.0.0"); err != nil {
		t.Fatalf("VerifyModuleVersion valid failed: %v", err)
	}
	if err := VerifyModuleVersion("github.com/zqk-os/zqk", ">=2.0.0"); err == nil {
		t.Fatal("expected module version mismatch error")
	}
	if err := VerifyModuleVersion("github.com/zqk-os/zqk", ">=bad"); err == nil {
		t.Fatal("expected invalid module constraint error")
	}
	GetModuleVersion = func(string) (string, error) { return "bad-ver", nil }
	if err := VerifyModuleVersion("github.com/zqk-os/zqk", ">=1.0.0"); err == nil {
		t.Fatal("expected module version parse error")
	}
}
