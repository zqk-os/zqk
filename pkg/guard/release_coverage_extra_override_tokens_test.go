package guard

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeOverrideToken(t *testing.T, path string, token SignedOverrideToken) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageExtraLoadOverrideToken(t *testing.T) {
	root := t.TempDir()

	explicit := filepath.Join(root, "explicit.json")
	writeOverrideToken(t, explicit, SignedOverrideToken{DisparityID: "DSP-explicit", ApprovedAt: "2026-12-20T00:00:00Z"})
	token, err := loadOverrideToken(root, " "+explicit+" ", "ATT-1")
	if err != nil || token == nil || token.DisparityID != "DSP-explicit" {
		t.Fatalf("explicit token = %+v, err %v", token, err)
	}

	writeOverrideToken(t, OverrideFilePath(root, "DSP-by-id"), SignedOverrideToken{DisparityID: "DSP-by-id"})
	token, err = loadOverrideToken(root, "DSP-by-id", "ATT-1")
	if err != nil || token == nil || token.DisparityID != "DSP-by-id" {
		t.Fatalf("token by disparity id = %+v, err %v", token, err)
	}

	if _, err := loadOverrideToken(root, filepath.Join(root, "missing.json"), "ATT-1"); err == nil {
		t.Fatal("missing override file succeeded")
	}
	invalid := filepath.Join(root, "invalid.json")
	if err := fileutil.WriteFile(invalid, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOverrideToken(root, invalid, "ATT-1"); err == nil {
		t.Fatal("invalid override JSON succeeded")
	}

	if _, err := loadOverrideToken(t.TempDir(), "", "ATT-1"); err == nil {
		t.Fatal("missing overrides directory succeeded")
	}

	dir := overridesDir(root)
	writeOverrideToken(t, filepath.Join(dir, "older.json"), SignedOverrideToken{
		DisparityID: "DSP-older",
		ApprovedAt:  "2026-12-01T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-match"},
	})
	writeOverrideToken(t, filepath.Join(dir, "newer.json"), SignedOverrideToken{
		DisparityID: "DSP-newer",
		ApprovedAt:  "2026-12-10T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-match"},
	})
	writeOverrideToken(t, filepath.Join(dir, "other.json"), SignedOverrideToken{
		DisparityID: "DSP-other",
		ApprovedAt:  "2026-12-19T00:00:00Z",
		Disparity:   DisparityRequest{AttestationID: "ATT-other"},
	})
	if err := fileutil.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, "nested.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	token, err = loadOverrideToken(root, "", "ATT-match")
	if err != nil || token == nil || token.DisparityID != "DSP-newer" {
		t.Fatalf("discovered token = %+v, err %v", token, err)
	}
	token, err = loadOverrideToken(root, "  ", "ATT-none")
	if err != nil || token != nil {
		t.Fatalf("unmatched attestation token = %+v, err %v", token, err)
	}
}

func TestReleaseCoverageExtraProtectedTestEvidence(t *testing.T) {
	att := &Attestation{ID: "ATT-1"}
	if err := verifyProtectedTestEvidence(t.TempDir(), []string{"README.md"}, []string{"pkg/guard/**"}, att); err != nil {
		t.Fatalf("unprotected files error = %v", err)
	}
	matched, pattern := MatchProtectedPath("pkg/guard/attest.go", []string{"pkg/guard/**"})
	if !matched || pattern != "pkg/guard/**" {
		t.Fatalf("protected path match = %v, pattern %q", matched, pattern)
	}
	if err := verifyProtectedTestEvidence(t.TempDir(), []string{"pkg/guard/attest.go"}, []string{"pkg/guard/**"}, att); err != nil {
		t.Fatalf("protected path without required grant tests: %v", err)
	}
}
