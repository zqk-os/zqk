package vet

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/packagereadme"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckDocumentationQuality_PackageREADMECatalogDrift(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "alpha")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "alpha.go"), []byte("// Package alpha provides catalog drift helpers.\npackage alpha\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write go: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "pkg", "README.md"), []byte("# stale\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	// docs/ required for other checks; keep empty-ish so only catalog fires.
	if err := fileutil.MkdirAll(filepath.Join(root, "docs", "guides"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "docs", "guides", "ok.md"), []byte("# Ok\nShort.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	cfg := &GatesConfig{}
	cfg.DocScrutiny.Enabled = true
	cfg.DocScrutiny.CheckPackageREADMECatalog = true

	findings, err := CheckDocumentationQuality(root, cfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}
	saw := false
	for _, f := range findings {
		if f.CheckID == checkIDPackageREADMECatalog {
			saw = true
			if f.Severity != SeverityError || f.Suite != suiteDocs {
				t.Fatalf("unexpected finding: %#v", f)
			}
		}
	}
	if !saw {
		t.Fatalf("expected %s finding, got %#v", checkIDPackageREADMECatalog, findings)
	}

	if _, err := packagereadme.Sync(root, packagereadme.SyncOptions{Targets: []string{packagereadme.TargetPkg}}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	findings, err = CheckDocumentationQuality(root, cfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality after sync: %v", err)
	}
	for _, f := range findings {
		if f.CheckID == checkIDPackageREADMECatalog {
			t.Fatalf("expected no catalog drift after sync, got %#v", f)
		}
	}
}
