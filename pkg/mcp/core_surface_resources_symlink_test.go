package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSanitizeCoreGrepPath_BlocksSymlinkEscapeAndAllowsContained(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	projectRoot := filepath.Join(parent, "repo")
	outsideDir := filepath.Join(parent, "outside")
	inDir := filepath.Join(projectRoot, "pkg", "demo")

	if err := fileutil.MkdirAll(inDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir inDir: %v", err)
	}
	if err := fileutil.MkdirAll(outsideDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir outsideDir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), paths.FilePerm600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(projectRoot, "escape_dir")); err != nil {
		t.Fatalf("symlink escape_dir: %v", err)
	}

	got, err := sanitizeCoreGrepPath(projectRoot, "pkg/demo")
	if err != nil || got != filepath.Join("pkg", "demo") {
		t.Fatalf("expected valid contained path pkg/demo, got %q err=%v", got, err)
	}

	if _, err := sanitizeCoreGrepPath(projectRoot, "../outside"); err == nil {
		t.Fatal("expected lexical traversal ../outside to be rejected")
	}

	if _, err := sanitizeCoreGrepPath(projectRoot, "escape_dir"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink escape_dir to be rejected, got err=%v", err)
	}

	if _, err := sanitizeCoreGrepPath(projectRoot, "escape_dir/nonexistent/child.go"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected nonexistent child under symlink escape_dir to be rejected, got err=%v", err)
	}
}

func TestNormalizeResourcePath_BlocksSymlinkEscapeAndOutsidePaths(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	projectRoot := filepath.Join(parent, "repo")
	archDir := filepath.Join(projectRoot, "docs", "architecture")
	outsideDir := filepath.Join(parent, "outside")

	if err := fileutil.MkdirAll(archDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir archDir: %v", err)
	}
	if err := fileutil.MkdirAll(outsideDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir outsideDir: %v", err)
	}
	okDoc := filepath.Join(archDir, "design.md")
	if err := fileutil.WriteFile(okDoc, []byte("# Design"), paths.FilePerm600); err != nil {
		t.Fatalf("write design.md: %v", err)
	}
	secretFile := filepath.Join(outsideDir, "secret.md")
	if err := fileutil.WriteFile(secretFile, []byte("TOP SECRET"), paths.FilePerm600); err != nil {
		t.Fatalf("write secret.md: %v", err)
	}
	escapeLink := filepath.Join(archDir, "leak.md")
	if err := os.Symlink(secretFile, escapeLink); err != nil {
		t.Fatalf("symlink leak.md: %v", err)
	}

	norm, ok := normalizeResourcePath(okDoc, projectRoot)
	if !ok || norm != "docs/architecture/design.md" {
		t.Fatalf("expected docs/architecture/design.md, got (%q, %v)", norm, ok)
	}

	if norm, ok := normalizeResourcePath(secretFile, projectRoot); ok {
		t.Fatalf("expected outside path to be rejected, got (%q, true)", norm)
	}

	if norm, ok := normalizeResourcePath(escapeLink, projectRoot); ok {
		t.Fatalf("expected symlink escape to be rejected, got (%q, true)", norm)
	}
}

func TestResourceLoader_BlocksPathTraversalAndSymlinkEscape(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	projectRoot := filepath.Join(parent, "repo")
	docsDir := filepath.Join(projectRoot, "docs")
	outsideDir := filepath.Join(parent, "outside")

	if err := fileutil.MkdirAll(docsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir docsDir: %v", err)
	}
	if err := fileutil.MkdirAll(outsideDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir outsideDir: %v", err)
	}
	okFile := filepath.Join(docsDir, "ok.md")
	if err := fileutil.WriteFile(okFile, []byte("# OK"), paths.FilePerm600); err != nil {
		t.Fatalf("write ok.md: %v", err)
	}
	secretFile := filepath.Join(outsideDir, "secret.md")
	if err := fileutil.WriteFile(secretFile, []byte("OUTSIDE SECRET"), paths.FilePerm600); err != nil {
		t.Fatalf("write secret.md: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(docsDir, "leak.md")); err != nil {
		t.Fatalf("symlink leak.md: %v", err)
	}

	loader := NewResourceLoader(projectRoot, NewResourceURISchemeResolver(), NewResourceMIMEAdapterRegistry())

	// Contained relative and absolute URIs succeed.
	if res, err := loader.LoadResource("file://docs/ok.md"); err != nil || string(res.Content) != "# OK" {
		t.Fatalf("expected contained relative URI to succeed, got res=%+v err=%v", res, err)
	}
	if res, err := loader.LoadResource("file://" + okFile); err != nil || string(res.Content) != "# OK" {
		t.Fatalf("expected contained absolute URI to succeed, got res=%+v err=%v", res, err)
	}

	// Relative traversal, absolute outside path, and symlink escape all rejected.
	for _, badURI := range []string{
		"file://../outside/secret.md",
		"file://" + secretFile,
		"file://docs/leak.md",
	} {
		if _, err := loader.LoadResource(badURI); err == nil || !strings.Contains(err.Error(), "escapes project root") {
			t.Fatalf("expected %q to fail with escapes project root, got err=%v", badURI, err)
		}
	}
}
