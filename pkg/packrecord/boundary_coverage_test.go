package packrecord

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoad_EdgeAndSkippingPaths(t *testing.T) {
	if err := Load(""); err != nil {
		t.Fatalf("Load empty root must return nil, got %v", err)
	}

	// Store path is a regular file -> ReadDir returns non-ENOENT error.
	badRoot := t.TempDir()
	storeFile := filepath.Join(badRoot, paths.ProjectDataDir, storeDirName)
	if err := fileutil.EnsureDir(filepath.Dir(storeFile)); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	if err := fileutil.WriteFile(storeFile, []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write store file: %v", err)
	}
	if err := Load(badRoot); err == nil || !strings.Contains(err.Error(), "pack record:") {
		t.Fatalf("expected pack record error when store is a file, got %v", err)
	}

	// Store contains a non-dir entry, a bucket with a non-dir entry, and a pack dir missing kindpack.yaml.
	root := t.TempDir()
	store := filepath.Join(root, paths.ProjectDataDir, storeDirName)
	if err := fileutil.EnsureDir(filepath.Join(store, "a", "orphan-pack")); err != nil {
		t.Fatalf("ensure dirs: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(store, "stray.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write stray: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(store, "a", "stray2.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write stray2: %v", err)
	}
	if err := Load(root); err != nil {
		t.Fatalf("Load with stray files and manifest-less dir must succeed, got %v", err)
	}
}

func TestVerifyAndValidName_ErrorBoundaries(t *testing.T) {
	t.Run("validName_edges", func(t *testing.T) {
		for _, bad := range []string{"", strings.Repeat("a", 64), "-leading-dash", "UpperCase", "has_underscore"} {
			if err := validName(bad); err == nil {
				t.Fatalf("expected validName(%q) to fail", bad)
			}
		}
		if err := validName("pack-v2"); err != nil {
			t.Fatalf("expected validName(pack-v2) to pass, got %v", err)
		}
	})

	t.Run("invalid_manifest_yaml", func(t *testing.T) {
		dir := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte(":::bad-yaml"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil {
			t.Fatal("expected invalid manifest yaml error")
		}
	})

	t.Run("no_kinds_and_duplicate_kind_and_bad_spec", func(t *testing.T) {
		dir := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: demo\nkinds: []\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "declares no kinds") {
			t.Fatalf("expected declares no kinds error, got %v", err)
		}

		if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: demo\nkinds: [BadKind]\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil {
			t.Fatal("expected invalid kind name error")
		}

		// Valid first kind, duplicate second kind -> must fail after first kind passes.
		if err := fileutil.EnsureDir(filepath.Join(dir, specSubdir)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.EnsureDir(filepath.Join(dir, lifecycleSubdir)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: demo\nkinds: [widget, widget]\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, specSubdir, "widget.yaml"), []byte("ontology: widget\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, lifecycleSubdir, "widget_lifecycle.yaml"), []byte("name: widget\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "duplicate kind") {
			t.Fatalf("expected duplicate kind error, got %v", err)
		}

		// Malformed spec YAML.
		if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte("name: demo\nkinds: [widget]\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, specSubdir, "widget.yaml"), []byte(":::bad"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil {
			t.Fatal("expected malformed spec yaml error")
		}

		// Empty lifecycle map.
		if err := fileutil.WriteFile(filepath.Join(dir, specSubdir, "widget.yaml"), []byte("ontology: widget\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, lifecycleSubdir, "widget_lifecycle.yaml"), []byte("{}\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := verify(dir); err == nil || !strings.Contains(err.Error(), "lifecycle is not a spec") {
			t.Fatalf("expected lifecycle not a spec error, got %v", err)
		}
	})
}

func TestInstallAndCopyFile_ErrorBoundaries(t *testing.T) {
	src := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(src, specSubdir)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Join(src, lifecycleSubdir)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(src, manifestName), []byte("name: demo-pack\nkinds: [widget]\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(src, specSubdir, "widget.yaml"), []byte("ontology: widget\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(src, lifecycleSubdir, "widget_lifecycle.yaml"), []byte("name: widget\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(src, ""); err == nil || !strings.Contains(err.Error(), "project root is empty") {
		t.Fatalf("expected empty project root error, got %v", err)
	}

	// copyVerified failure when .zqk is a regular file.
	badRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(src, badRoot); err == nil {
		t.Fatal("expected Install error when .zqk is a regular file")
	}

	// copyFile missing src and already-existing dest.
	dst := filepath.Join(t.TempDir(), "existing.yaml")
	if err := fileutil.WriteFile(dst, []byte("exists"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(t.TempDir(), "missing.yaml"), dst); err == nil {
		t.Fatal("expected copyFile missing src error")
	}
	if err := copyFile(filepath.Join(src, manifestName), dst); err == nil {
		t.Fatal("expected copyFile O_EXCL existing dest error")
	}
}
