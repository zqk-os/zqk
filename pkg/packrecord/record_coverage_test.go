package packrecord

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeValidPackSource(t *testing.T, dir, packName, kindName string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Join(dir, specSubdir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, lifecycleSubdir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	manifest := "name: " + packName + "\nkinds:\n  - " + kindName + "\n"
	if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	spec := "ontology: " + kindName + "\nfields: {}\n"
	if err := fileutil.WriteFile(filepath.Join(dir, specSubdir, kindName+".yaml"), []byte(spec), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	life := "states:\n  - draft\n"
	if err := fileutil.WriteFile(filepath.Join(dir, lifecycleSubdir, kindName+"_lifecycle.yaml"), []byte(life), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
}

func TestValidName_Boundaries(t *testing.T) {
	valid := []string{"a", "alpha-1", "pack99", strings.Repeat("a", 63)}
	for _, name := range valid {
		if err := validName(name); err != nil {
			t.Errorf("validName(%q) unexpected error: %v", name, err)
		}
	}
	invalid := []string{
		"",
		strings.Repeat("a", 64),
		"-leading",
		"1digitstart",
		"UpperCase",
		"has_underscore",
		"has.dot",
		"a..b",
	}
	for _, name := range invalid {
		if err := validName(name); err == nil {
			t.Errorf("validName(%q) expected error, got nil", name)
		}
	}
}

func TestVerify_AllErrorPaths(t *testing.T) {
	t.Run("missing manifest", func(t *testing.T) {
		if _, err := verify(t.TempDir()); err == nil {
			t.Fatal("expected error for missing manifest")
		}
	})

	t.Run("malformed manifest yaml", func(t *testing.T) {
		dir := t.TempDir()
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte(":\t:invalid"), paths.FilePerm644)
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error for malformed manifest")
		}
	})

	t.Run("invalid pack name", func(t *testing.T) {
		dir := t.TempDir()
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: BadName\nkinds: [widget]\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error for invalid pack name")
		}
	})

	t.Run("no kinds declared", func(t *testing.T) {
		dir := t.TempDir()
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: empty-pack\nkinds: []\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error when no kinds declared")
		}
	})

	t.Run("invalid kind name", func(t *testing.T) {
		dir := t.TempDir()
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: good-pack\nkinds:\n  - BadKind\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error for invalid kind name")
		}
	})

	t.Run("duplicate kind", func(t *testing.T) {
		dir := t.TempDir()
		writeValidPackSource(t, dir, "dup-pack", "widget")
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: dup-pack\nkinds:\n  - widget\n  - widget\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "duplicate kind") {
			t.Fatalf("expected duplicate kind error, got %v", err)
		}
	})

	t.Run("missing spec file", func(t *testing.T) {
		dir := t.TempDir()
		_ = fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: nospec\nkinds:\n  - widget\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error for missing spec file")
		}
	})

	t.Run("mismatched spec ontology", func(t *testing.T) {
		dir := t.TempDir()
		writeValidPackSource(t, dir, "mismatch-pack", "widget")
		_ = fileutil.WriteFile(filepath.Join(dir, specSubdir, "widget.yaml"), []byte("ontology: gadget\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "ontology") {
			t.Fatalf("expected ontology mismatch error, got %v", err)
		}
	})

	t.Run("missing lifecycle file", func(t *testing.T) {
		dir := t.TempDir()
		writeValidPackSource(t, dir, "nolife-pack", "widget")
		_ = fileutil.Remove(filepath.Join(dir, lifecycleSubdir, "widget_lifecycle.yaml"))
		if _, err := verify(dir); err == nil {
			t.Fatal("expected error for missing lifecycle file")
		}
	})

	t.Run("empty lifecycle file", func(t *testing.T) {
		dir := t.TempDir()
		writeValidPackSource(t, dir, "emptylife-pack", "widget")
		_ = fileutil.WriteFile(filepath.Join(dir, lifecycleSubdir, "widget_lifecycle.yaml"), []byte("{}\n"), paths.FilePerm644)
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "not a spec") {
			t.Fatalf("expected empty lifecycle error, got %v", err)
		}
	})
}

func TestInstall_And_Load_EdgeCases(t *testing.T) {
	src := t.TempDir()
	writeValidPackSource(t, src, "covpack1", "covwidget")

	// Empty projectRoot fails
	if _, err := Install(src, ""); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	// Load on empty root or root without installed-packs is a clean no-op
	if err := Load(""); err != nil {
		t.Fatalf("Load empty root failed: %v", err)
	}
	projectRoot := t.TempDir()
	if err := Load(projectRoot); err != nil {
		t.Fatalf("Load nonexistent store failed: %v", err)
	}

	// First Install succeeds; second Install fails as already recorded
	m, err := Install(src, projectRoot)
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if m.Name != "covpack1" {
		t.Fatalf("unexpected manifest name: %s", m.Name)
	}
	if _, err := Install(src, projectRoot); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("expected already recorded error, got %v", err)
	}

	// Place non-dir files & manifest-less subdirs inside store so Load skips them cleanly
	store := filepath.Join(projectRoot, paths.ProjectDataDir, storeDirName)
	_ = fileutil.WriteFile(filepath.Join(store, "stray-file.txt"), []byte("x"), paths.FilePerm644)
	_ = fileutil.WriteFile(filepath.Join(store, "c", "stray-in-bucket.txt"), []byte("x"), paths.FilePerm644)
	_ = fileutil.MkdirAll(filepath.Join(store, "c", "incomplete-pack"), paths.DirPerm755)

	if err := Load(projectRoot); err != nil {
		t.Fatalf("Load with stray entries failed: %v", err)
	}

	// Load when store path is a regular file returns error
	badRoot := t.TempDir()
	badStore := filepath.Join(badRoot, paths.ProjectDataDir, storeDirName)
	_ = fileutil.MkdirAll(filepath.Dir(badStore), paths.DirPerm755)
	_ = fileutil.WriteFile(badStore, []byte("not-a-dir"), paths.FilePerm644)
	if err := Load(badRoot); err == nil {
		t.Fatal("expected error when store is a regular file")
	}

	// copyFile missing source returns error
	if err := copyFile(filepath.Join(src, "missing.yaml"), filepath.Join(projectRoot, "out.yaml")); err == nil {
		t.Fatal("expected error for missing copyFile source")
	}
}
