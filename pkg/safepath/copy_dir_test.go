package safepath

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func mustEnsureDir(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatalf("EnsureDir(%s): %v", dir, err)
	}
}

func mustWriteModeFile(t *testing.T, path, content string, mode fileutil.FileMode) {
	t.Helper()
	if err := fileutil.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func setupCopyPair(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	mustEnsureDir(t, src)
	return root, src, dst
}

func TestCopyDir_SuccessAndModePreservation(t *testing.T) {
	t.Parallel()

	_, src, dst := setupCopyPair(t)
	mustEnsureDir(t, filepath.Join(src, "sub", "deep"))
	mustEnsureDir(t, filepath.Join(src, "empty"))

	files := []struct {
		rel     string
		content string
		mode    fileutil.FileMode
	}{
		{rel: "top.txt", content: "top-content", mode: 0o644},
		{rel: filepath.Join("sub", "run.sh"), content: "#!/bin/sh\necho ok\n", mode: 0o755},
		{rel: filepath.Join("sub", "deep", "secret.dat"), content: "payload", mode: 0o600},
	}

	for _, f := range files {
		full := filepath.Join(src, f.rel)
		mustWriteModeFile(t, full, f.content, f.mode)
		if err := fileutil.Chmod(full, f.mode); err != nil {
			t.Fatalf("Chmod(%s): %v", f.rel, err)
		}
	}

	if err := CopyDir(src, dst); err != nil {
		t.Fatalf("CopyDir failed: %v", err)
	}

	emptyInfo, err := fileutil.Stat(filepath.Join(dst, "empty"))
	if err != nil || !emptyInfo.IsDir() {
		t.Fatalf("expected empty dir to be copied, info=%v err=%v", emptyInfo, err)
	}

	for _, f := range files {
		copied := filepath.Join(dst, f.rel)
		gotBytes, err := fileutil.ReadFile(copied)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f.rel, err)
		}
		if string(gotBytes) != f.content {
			t.Fatalf("content mismatch for %s: got %q want %q", f.rel, string(gotBytes), f.content)
		}
		info, err := fileutil.Stat(copied)
		if err != nil {
			t.Fatalf("Stat(%s): %v", f.rel, err)
		}
		if info.Mode().Perm() != f.mode {
			t.Fatalf("mode mismatch for %s: got %o want %o", f.rel, info.Mode().Perm(), f.mode)
		}
	}
}

func TestCopyDir_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("missing source directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := CopyDir(filepath.Join(root, "does-not-exist"), filepath.Join(root, "dst")); err == nil {
			t.Fatal("expected error for missing source directory")
		}
	})

	t.Run("empty destination root", func(t *testing.T) {
		t.Parallel()
		if err := CopyDir(t.TempDir(), ""); err == nil {
			t.Fatal("expected error for empty destination root")
		}
	})

	t.Run("dangling symlink in source fails open", func(t *testing.T) {
		t.Parallel()
		root, src, dst := setupCopyPair(t)
		if err := fileutil.Symlink(filepath.Join(root, "missing-target"), filepath.Join(src, "dangling")); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		if err := CopyDir(src, dst); err == nil {
			t.Fatal("expected error copying dangling symlink")
		}
	})

	t.Run("destination file blocks directory creation", func(t *testing.T) {
		t.Parallel()
		_, src, dst := setupCopyPair(t)
		mustEnsureDir(t, filepath.Join(src, "sub"))
		mustEnsureDir(t, dst)
		mustWriteModeFile(t, filepath.Join(dst, "sub"), "blocker", 0o644)
		if err := CopyDir(src, dst); err == nil {
			t.Fatal("expected error when destination file blocks EnsureDir")
		}
	})

	t.Run("destination directory blocks file creation", func(t *testing.T) {
		t.Parallel()
		_, src, dst := setupCopyPair(t)
		mustWriteModeFile(t, filepath.Join(src, "entry"), "data", 0o644)
		mustEnsureDir(t, filepath.Join(dst, "entry"))
		if err := CopyDir(src, dst); err == nil {
			t.Fatal("expected error when destination directory blocks file Create")
		}
	})
}

func TestCopyDir_SymlinkAndSingleFileErrors(t *testing.T) {
	t.Parallel()

	t.Run("destination escaping symlink rejected", func(t *testing.T) {
		t.Parallel()
		root, src, dst := setupCopyPair(t)
		outside := filepath.Join(root, "outside")
		mustEnsureDir(t, dst)
		mustEnsureDir(t, outside)
		mustWriteModeFile(t, filepath.Join(src, "link"), "x", 0o644)
		if err := fileutil.Symlink(filepath.Join(outside, "target"), filepath.Join(dst, "link")); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		if err := CopyDir(src, dst); err == nil {
			t.Fatal("expected error when destination contains escaping symlink")
		}
	})

	t.Run("copySingleFileWithMode parent blocked and directory read error", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		srcFile := filepath.Join(root, "src.txt")
		mustWriteModeFile(t, srcFile, "hello", 0o644)
		blocker := filepath.Join(root, "blocker")
		mustWriteModeFile(t, blocker, "file", 0o644)
		if err := copySingleFileWithMode(srcFile, filepath.Join(blocker, "child.txt")); err == nil {
			t.Fatal("expected EnsureDir error when parent of dstPath is a file")
		}

		srcDir := filepath.Join(root, "dirsrc")
		mustEnsureDir(t, srcDir)
		if err := copySingleFileWithMode(srcDir, filepath.Join(root, "out.txt")); err == nil {
			t.Fatal("expected io.Copy error when copying directory as file")
		}
	})
}
