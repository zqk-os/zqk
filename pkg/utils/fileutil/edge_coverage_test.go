package fileutil

import (
	"path/filepath"
	"testing"
	"time"
)

func TestFileutil_WriteAndOpenErrorBranches(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	subDir := filepath.Join(dir, "subdir")
	if err := EnsureDir(subDir); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	// WriteFileAtomic & WriteDurableFile: parent blocked by file + target is a dir.
	if err := WriteFileAtomic(filepath.Join(blocker, "child"), []byte("a"), standardFilePerm); err == nil {
		t.Fatal("expected WriteFileAtomic error when parent is a file")
	}
	if err := WriteFileAtomic(subDir, []byte("a"), standardFilePerm); err == nil {
		t.Fatal("expected WriteFileAtomic error when target is a directory")
	}
	if err := WriteDurableFile(filepath.Join(blocker, "child"), []byte("a"), standardFilePerm); err == nil {
		t.Fatal("expected WriteDurableFile error when parent is a file")
	}
	if err := WriteDurableFile(subDir, []byte("a"), standardFilePerm); err == nil {
		t.Fatal("expected WriteDurableFile error when target is a directory")
	}

	// writeFileWithMode error path.
	if err := WriteSecureFile(subDir, []byte("a")); err == nil {
		t.Fatal("expected WriteSecureFile error on directory target")
	}

	// WriteSecureJSONIndent error paths.
	if err := WriteSecureJSONIndent(filepath.Join(blocker, "cfg.json"), map[string]int{"a": 1}); err == nil {
		t.Fatal("expected WriteSecureJSONIndent error when parent is a file")
	}
	if err := WriteSecureJSONIndent(filepath.Join(dir, "bad.json"), make(chan int)); err == nil {
		t.Fatal("expected WriteSecureJSONIndent marshal error")
	}

	// AppendJSONLine error paths.
	if err := AppendJSONLine(filepath.Join(dir, "bad.jsonl"), make(chan int)); err == nil {
		t.Fatal("expected AppendJSONLine marshal error")
	}
	if err := AppendJSONLine(filepath.Join(blocker, "bad.jsonl"), map[string]int{"a": 1}); err == nil {
		t.Fatal("expected AppendJSONLine parent error")
	}
	if err := AppendJSONLine(subDir, map[string]int{"a": 1}); err == nil {
		t.Fatal("expected AppendJSONLine open error on directory")
	}

	// OpenSecureTrunc & OpenAppend error paths.
	if _, err := OpenSecureTrunc(subDir); err == nil {
		t.Fatal("expected OpenSecureTrunc error on directory")
	}
	if _, err := OpenAppend(subDir); err == nil {
		t.Fatal("expected OpenAppend error on directory")
	}

	// Exists edge cases.
	if Exists("   ") {
		t.Fatal("expected Exists(whitespace) == false")
	}
	if Exists("bad\x00path") {
		t.Fatal("expected Exists(null byte) == false")
	}
}

func TestFileutil_EnsureSymlinkEdges(t *testing.T) {
	dir := t.TempDir()
	targetA := filepath.Join(dir, "targetA")
	targetB := filepath.Join(dir, "targetB")
	if err := WriteStandardFile(targetA, []byte("a")); err != nil {
		t.Fatalf("write targetA: %v", err)
	}
	if err := WriteStandardFile(targetB, []byte("b")); err != nil {
		t.Fatalf("write targetB: %v", err)
	}

	// Existing regular file returned unmodified.
	regFile := filepath.Join(dir, "regular")
	if err := WriteStandardFile(regFile, []byte("keep")); err != nil {
		t.Fatalf("write regFile: %v", err)
	}
	got, err := EnsureSymlink(regFile, targetA)
	if err != nil || got != regFile {
		t.Fatalf("EnsureSymlink(regular) = (%q, %v), want (%q, nil)", got, err, regFile)
	}

	// Create symlink, then call again (already pointing to targetA), then retarget to targetB.
	linkPath := filepath.Join(dir, "link")
	if _, err := EnsureSymlink(linkPath, targetA); err != nil {
		t.Fatalf("EnsureSymlink create: %v", err)
	}
	if _, err := EnsureSymlink(linkPath, targetA); err != nil {
		t.Fatalf("EnsureSymlink idempotent: %v", err)
	}
	if _, err := EnsureSymlink(linkPath, targetB); err != nil {
		t.Fatalf("EnsureSymlink retarget: %v", err)
	}
	dest, err := Readlink(linkPath)
	if err != nil || dest != "targetB" {
		t.Fatalf("Readlink = (%q, %v), want targetB", dest, err)
	}

	// Blocked parent dir fails EnsureDir.
	if _, err := EnsureSymlink(filepath.Join(regFile, "nested-link"), targetA); err == nil {
		t.Fatal("expected EnsureSymlink error when parent is a regular file")
	}
}

func TestFileutil_FSWrapperErrorPaths(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist")
	file := filepath.Join(dir, "file.txt")
	if err := WriteStandardFile(file, []byte("hello")); err != nil {
		t.Fatalf("write file: %v", err)
	}
	nonEmptyDir := filepath.Join(dir, "nonempty")
	if err := EnsureDir(nonEmptyDir); err != nil {
		t.Fatalf("mkdir nonempty: %v", err)
	}
	if err := WriteStandardFile(filepath.Join(nonEmptyDir, "f"), []byte("1")); err != nil {
		t.Fatalf("write child: %v", err)
	}

	if err := Mkdir("", standardDirPerm); err == nil {
		t.Fatal("expected Mkdir error for empty path")
	}
	if _, err := MkdirTemp(missing, "p-*"); err == nil {
		t.Fatal("expected MkdirTemp error in missing dir")
	}
	if _, err := CreateTemp(missing, "p-*"); err == nil {
		t.Fatal("expected CreateTemp error in missing dir")
	}
	now := time.Now()
	if err := Chtimes(missing, now, now); err == nil {
		t.Fatal("expected Chtimes error on missing file")
	}
	if err := Link(missing, filepath.Join(dir, "hl")); err == nil {
		t.Fatal("expected Link error on missing source")
	}
	if err := Symlink(file, filepath.Join(missing, "sl")); err == nil {
		t.Fatal("expected Symlink error in missing dir")
	}
	if _, err := Readlink(file); err == nil {
		t.Fatal("expected Readlink error on regular file")
	}
	if err := RemoveFileIfExists(nonEmptyDir); err == nil {
		t.Fatal("expected RemoveFileIfExists error on non-empty dir")
	}
	if err := Rename(missing, filepath.Join(dir, "dst")); err == nil {
		t.Fatal("expected Rename error on missing source")
	}
	if _, err := Lstat(""); err == nil {
		t.Fatal("expected Lstat error on empty path")
	}
	if _, err := Stat(""); err == nil {
		t.Fatal("expected Stat error on empty path")
	}
	if _, err := ReadDir(file); err == nil {
		t.Fatal("expected ReadDir error on regular file")
	}
	if err := SyncDir(missing); err == nil {
		t.Fatal("expected SyncDir error on missing dir")
	}
	if IsPathWithinDir(filepath.Join(dir, "..", "outside"), dir) {
		t.Fatal("expected IsPathWithinDir to reject parent escape")
	}
	if !IsPathWithinDir(file, dir) {
		t.Fatal("expected IsPathWithinDir to accept child file")
	}
}
