package bootstrap

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEmbeddedDir_ValidationAndListing(t *testing.T) {
	for _, bad := range []string{"", ".", "./", "/"} {
		if _, err := ReadEmbeddedDir(bad); err == nil {
			t.Fatalf("expected error for invalid relDir %q", bad)
		}
	}

	// Find a real directory from the embedded bootstrap manifest so this test
	// stays portable across community and studio bootstrap archives.
	paths := ManifestPaths()
	var sampleDir string
	for _, p := range paths {
		if !strings.HasSuffix(p, ".yaml") {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(p))
		if dir != "" && dir != "." {
			sampleDir = dir
			break
		}
	}
	if sampleDir == "" {
		t.Fatal("expected at least one nested file in bootstrap manifest")
	}

	files, err := ReadEmbeddedDir(sampleDir)
	if err != nil {
		t.Fatalf("ReadEmbeddedDir(%q) failed: %v", sampleDir, err)
	}
	if len(files) == 0 {
		t.Fatalf("expected at least one file in embedded dir %q", sampleDir)
	}
	for base := range files {
		if strings.Contains(base, "/") {
			t.Fatalf("expected direct basename key, got %q", base)
		}
	}

	// Non-existent directory returns an empty map without error.
	missing, err := ReadEmbeddedDir("does/not/exist/anywhere")
	if err != nil {
		t.Fatalf("ReadEmbeddedDir(missing) unexpected error: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("expected empty map for missing dir, got %d entries", len(missing))
	}
}

func TestFormatSyncSpecsTextResult_AllBranches(t *testing.T) {
	// 1. Dry-run up-to-date
	text, err := FormatSyncSpecsTextResult(&SyncSpecsResult{UpToDate: []string{"a.yaml", "b.yaml"}}, true, "zqk sync specs")
	if err != nil {
		t.Fatalf("expected nil error for up-to-date dry-run, got %v", err)
	}
	if !strings.Contains(text, "All 2 built-in spec file(s) are up to date.") {
		t.Fatalf("unexpected dry-run up-to-date text: %q", text)
	}

	// 2. Dry-run outdated
	text, err = FormatSyncSpecsTextResult(&SyncSpecsResult{Outdated: []string{"specs/a.yaml"}}, true, "zqk sync specs")
	if err == nil || !strings.Contains(err.Error(), "1 built-in spec file(s) out of date") {
		t.Fatalf("expected outdated error, got %v", err)
	}
	if !strings.Contains(text, "specs/a.yaml") || !strings.Contains(text, "zqk sync specs") {
		t.Fatalf("unexpected dry-run outdated text: %q", text)
	}

	// 3. Apply up-to-date
	text, err = FormatSyncSpecsTextResult(&SyncSpecsResult{UpToDate: []string{"a.yaml"}}, false, "zqk sync specs")
	if err != nil {
		t.Fatalf("expected nil error for up-to-date apply, got %v", err)
	}
	if !strings.Contains(text, "All 1 built-in spec file(s) are up to date.") {
		t.Fatalf("unexpected apply up-to-date text: %q", text)
	}

	// 4. Apply updated
	text, err = FormatSyncSpecsTextResult(&SyncSpecsResult{Updated: []string{"specs/a.yaml"}, UpToDate: []string{"specs/b.yaml"}}, false, "zqk sync specs")
	if err != nil {
		t.Fatalf("expected nil error for updated apply, got %v", err)
	}
	if !strings.Contains(text, "Synced 1 built-in spec file(s) (1 already up to date)") || !strings.Contains(text, "specs/a.yaml") {
		t.Fatalf("unexpected apply updated text: %q", text)
	}
}
