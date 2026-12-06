package fileutil

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteFileAtomic_SuccessOverwriteAndMissingDir(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")

	// Initial write
	if err := WriteFileAtomic(target, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic initial write failed: %v", err)
	}
	got, err := ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != `{"v":1}` {
		t.Fatalf("got %q, want %q", string(got), `{"v":1}`)
	}

	// Atomic overwrite leaves no stray .tmp files
	if err := WriteFileAtomic(target, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic overwrite failed: %v", err)
	}
	got, err = ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile after overwrite failed: %v", err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("got %q, want %q", string(got), `{"v":2}`)
	}
	entries, err := ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Fatalf("expected only state.json in dir, got %d entries", len(entries))
	}

	// Missing parent directory fails cleanly
	missing := filepath.Join(dir, "no-such-dir", "state.json")
	if err := WriteFileAtomic(missing, []byte("x"), 0o600); err == nil {
		t.Fatal("expected error for missing parent directory, got nil")
	}

	// Target is a directory -> rename fails and cleans up temp file
	targetDir := filepath.Join(dir, "existing-dir")
	if err := EnsureDir(targetDir); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := WriteFileAtomic(targetDir, []byte("x"), 0o600); err == nil {
		t.Fatal("expected rename error when target is a directory, got nil")
	}
	entries, err = ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir after failed rename: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("orphaned temp file remained after failed atomic rename: %s", e.Name())
		}
	}
}

func TestSameFile(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	if err := WriteFile(a, []byte("a"), 0o600); err != nil {
		t.Fatalf("WriteFile a: %v", err)
	}
	if err := WriteFile(b, []byte("b"), 0o600); err != nil {
		t.Fatalf("WriteFile b: %v", err)
	}
	fiA1, err := Stat(a)
	if err != nil {
		t.Fatalf("Stat a: %v", err)
	}
	fiA2, err := Stat(a)
	if err != nil {
		t.Fatalf("Stat a2: %v", err)
	}
	fiB, err := Stat(b)
	if err != nil {
		t.Fatalf("Stat b: %v", err)
	}
	if !SameFile(fiA1, fiA2) {
		t.Fatal("expected SameFile(a, a) == true")
	}
	if SameFile(fiA1, fiB) {
		t.Fatal("expected SameFile(a, b) == false")
	}
}

func TestEnsureSymlink_CreateIdempotentRetargetAndNonSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	dir := t.TempDir()
	target1 := filepath.Join(dir, "bin", "zqk-v1")
	target2 := filepath.Join(dir, "bin", "zqk-v2")
	linkPath := filepath.Join(dir, "bin", "zqk")

	if err := EnsureDir(filepath.Dir(target1)); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if err := WriteFile(target1, []byte("v1"), 0o700); err != nil {
		t.Fatalf("WriteFile target1: %v", err)
	}
	if err := WriteFile(target2, []byte("v2"), 0o700); err != nil {
		t.Fatalf("WriteFile target2: %v", err)
	}

	// Create sibling relative symlink
	got, err := EnsureSymlink(linkPath, target1)
	if err != nil {
		t.Fatalf("EnsureSymlink initial: %v", err)
	}
	if filepath.Base(got) != "zqk" {
		t.Fatalf("unexpected resolved link path: %q", got)
	}
	rawTarget, err := Readlink(linkPath)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if rawTarget != "zqk-v1" {
		t.Fatalf("expected relative sibling symlink zqk-v1, got %q", rawTarget)
	}

	// Idempotent re-run targeting same file
	got2, err := EnsureSymlink(linkPath, target1)
	if err != nil {
		t.Fatalf("EnsureSymlink idempotent: %v", err)
	}
	if got2 != got {
		t.Fatalf("idempotent path mismatch: %q vs %q", got2, got)
	}

	// Retarget existing symlink to target2
	if _, err := EnsureSymlink(linkPath, target2); err != nil {
		t.Fatalf("EnsureSymlink retarget: %v", err)
	}
	rawTarget, err = Readlink(linkPath)
	if err != nil {
		t.Fatalf("Readlink after retarget: %v", err)
	}
	if rawTarget != "zqk-v2" {
		t.Fatalf("expected retargeted symlink zqk-v2, got %q", rawTarget)
	}

	// Existing regular non-symlink file is preserved unmodified
	regular := filepath.Join(dir, "regular-file")
	if err := WriteFile(regular, []byte("keep-me"), 0o600); err != nil {
		t.Fatalf("WriteFile regular: %v", err)
	}
	gotReg, err := EnsureSymlink(regular, target1)
	if err != nil {
		t.Fatalf("EnsureSymlink on regular file: %v", err)
	}
	if gotReg != regular {
		t.Fatalf("expected regular path %q unchanged, got %q", regular, gotReg)
	}
	data, err := ReadFile(regular)
	if err != nil || string(data) != "keep-me" {
		t.Fatalf("regular file was unexpectedly modified: %q, err=%v", string(data), err)
	}
}

func TestWriteDurableFile_SuccessCreatesParentAndFailsOnDirTarget(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nested", "durable.txt")
	if err := WriteDurableFile(p, []byte("durable-payload"), 0o600); err != nil {
		t.Fatalf("WriteDurableFile: %v", err)
	}
	got, err := ReadFile(p)
	if err != nil || string(got) != "durable-payload" {
		t.Fatalf("ReadFile: got %q, err=%v", string(got), err)
	}
	// Attempting to write to an existing directory must fail cleanly.
	if err := WriteDurableFile(filepath.Join(dir, "nested"), []byte("x"), 0o600); err == nil {
		t.Fatal("expected error when target is a directory")
	}
}
