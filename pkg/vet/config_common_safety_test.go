package vet

import (
	"path/filepath"
	"testing"
)

func TestLoadConfigExplicitMissingPathFailsClosed(t *testing.T) {
	dir := t.TempDir()
	// Default (empty) configPath still falls back to DefaultConfig when config/gates.yaml is absent.
	cfg, err := LoadConfig(dir, "")
	if err != nil || cfg == nil {
		t.Fatalf("expected DefaultConfig fallback for empty configPath, got cfg=%v err=%v", cfg, err)
	}

	// Explicit missing configPath must fail closed instead of silently falling back.
	missing := filepath.Join(dir, "does-not-exist.yaml")
	if _, err := LoadConfig(dir, missing); err == nil {
		t.Fatal("expected error when explicit configPath does not exist")
	}
}

func TestIsPathExemptIgnoresBlankAndRootWildcardEntries(t *testing.T) {
	if isPathExempt("/abs/path/file.go", []string{"", "   ", "/", "/*"}) {
		t.Fatal("blank, '/', and '/*' exemptions must not exempt arbitrary absolute paths")
	}
	if !isPathExempt("pkg/vet/config.go", []string{"pkg/vet/*"}) {
		t.Fatal("expected pkg/vet/* to exempt pkg/vet/config.go")
	}
}

func TestMatchesScanDirsEnforcesDirectoryBoundary(t *testing.T) {
	if matchesScanDirs("pkgfoo/bar.go", []string{"pkg"}) {
		t.Fatal("scanDir 'pkg' must not match sibling prefix 'pkgfoo/bar.go'")
	}
	if !matchesScanDirs("pkg/bar.go", []string{"pkg"}) {
		t.Fatal("scanDir 'pkg' must match 'pkg/bar.go'")
	}
	if !matchesScanDirs("pkg/bar.go", []string{"pkg/"}) {
		t.Fatal("scanDir 'pkg/' must match 'pkg/bar.go'")
	}
}
