package packagereadme

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeCatalogFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageNormalizeTargets(t *testing.T) {
	got, err := NormalizeTargets(nil)
	if err != nil || !reflect.DeepEqual(got, []string{TargetPkg, TargetInternal}) {
		t.Fatalf("default targets = %v, err %v", got, err)
	}
	got, err = NormalizeTargets([]string{" all ", "pkg", "", "internal"})
	if err != nil || !reflect.DeepEqual(got, []string{TargetPkg, TargetInternal}) {
		t.Fatalf("deduplicated targets = %v, err %v", got, err)
	}
	got, err = NormalizeTargets([]string{"internal"})
	if err != nil || !reflect.DeepEqual(got, []string{"internal"}) {
		t.Fatalf("internal target = %v, err %v", got, err)
	}
	if _, err := NormalizeTargets([]string{"cmd"}); err == nil || !strings.Contains(err.Error(), "unknown package README catalog target") {
		t.Fatalf("unknown target error = %v", err)
	}
}

func TestReleaseCoverageInspectPackage(t *testing.T) {
	base := t.TempDir()
	pkg := filepath.Join(base, "sample")
	writeCatalogFile(t, filepath.Join(pkg, "sample.go"), "// Package sample provides sample catalog behavior for coverage tests.\npackage sample\n")
	writeCatalogFile(t, filepath.Join(pkg, "sample_test.go"), "package sample\n")
	writeCatalogFile(t, filepath.Join(pkg, "._sample.go"), "ignored")
	writeCatalogFile(t, filepath.Join(pkg, "notes.txt"), "ignored")
	writeCatalogFile(t, filepath.Join(pkg, "child", "child.go"), "package child\n")
	writeCatalogFile(t, filepath.Join(pkg, "docs", "notes.txt"), "no go files")
	writeCatalogFile(t, filepath.Join(pkg, ".hidden", "hidden.go"), "package hidden\n")
	writeCatalogFile(t, filepath.Join(pkg, "README.md"), "# Sample\n\n| column |\n\nSample packages describe [catalog behavior](https://example.com) with `code` details.\n")

	info, err := inspectPackage(base, "sample", "github.com/zqk-os/zqk/pkg")
	if err != nil {
		t.Fatalf("inspectPackage: %v", err)
	}
	if info.Name != "sample" || info.ImportPath != "github.com/zqk-os/zqk/pkg/sample" {
		t.Errorf("identity = %+v", info)
	}
	if info.ImplCount != 1 || info.TestCount != 1 {
		t.Errorf("file counts impl=%d test=%d", info.ImplCount, info.TestCount)
	}
	if !reflect.DeepEqual(info.Subpkgs, []string{"child"}) {
		t.Errorf("subpackages = %v", info.Subpkgs)
	}
	if !info.HasReadme {
		t.Error("README was not detected")
	}
	if info.Description != "Sample packages describe catalog behavior with code details." {
		t.Errorf("description = %q", info.Description)
	}

	if _, err := inspectPackage(base, "missing", "prefix"); err == nil {
		t.Fatal("missing package should fail")
	}

	hasGo, err := dirHasGoFiles(filepath.Join(pkg, "child"))
	if err != nil || !hasGo {
		t.Fatalf("child Go files = %v, err %v", hasGo, err)
	}
	hasGo, err = dirHasGoFiles(filepath.Join(pkg, "docs"))
	if err != nil || hasGo {
		t.Fatalf("docs Go files = %v, err %v", hasGo, err)
	}
	if _, err := dirHasGoFiles(filepath.Join(pkg, "absent")); err == nil {
		t.Fatal("missing directory should fail")
	}
}

func TestReleaseCoverageDescriptionExtraction(t *testing.T) {
	dir := t.TempDir()
	writeCatalogFile(t, filepath.Join(dir, "doc.go"), "/*\nPackage documented explains how documented packages behave.\n*/\npackage documented\n")
	if got := extractGoDocComment(dir); !strings.Contains(got, "documented packages behave") {
		t.Errorf("block comment description = %q", got)
	}

	lineDir := t.TempDir()
	writeCatalogFile(t, filepath.Join(lineDir, "impl.go"), "// Package lined describes line comment documentation for packages.\npackage lined\n")
	writeCatalogFile(t, filepath.Join(lineDir, "impl_test.go"), "// Package testonly should not be preferred over implementation.\npackage lined\n")
	if got := extractGoDocComment(lineDir); !strings.Contains(got, "line comment documentation") {
		t.Errorf("line comment description = %q", got)
	}
	if got := extractGoDocComment(filepath.Join(dir, "absent")); got != "" {
		t.Errorf("missing directory comment = %q", got)
	}
	if got := extractGoDocComment(t.TempDir()); got != "" {
		t.Errorf("empty directory comment = %q", got)
	}
	if got := extractReadmeDescription(filepath.Join(dir, "missing.md")); got != "" {
		t.Errorf("missing README description = %q", got)
	}

	if got := sanitizeDescription("<b>Alpha</b> | Beta\nGamma"); got != "Alpha / Beta Gamma" {
		t.Errorf("sanitized description = %q", got)
	}
	long := strings.Repeat("word ", 200)
	if got := sanitizeDescription(long); len([]rune(got)) > descMaxLen || !strings.HasSuffix(got, "...") {
		t.Errorf("long description was not truncated: length %d", len([]rune(got)))
	}

	fallback := filepath.Join(t.TempDir(), "plain")
	writeCatalogFile(t, filepath.Join(fallback, "plain.go"), "package plain\n")
	info, err := inspectPackage(filepath.Dir(fallback), "plain", "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if info.Description != "Plain component and domain abstractions for ZQK Core." {
		t.Errorf("fallback description = %q", info.Description)
	}
}
