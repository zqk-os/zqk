package fileutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileutilEdge_FSValidationAndErrorPaths(t *testing.T) {
	tmpDir := t.TempDir()
	badPath := filepath.Join(tmpDir, "bad\x00path")

	if err := Mkdir(badPath, StandardDirPerm); err == nil {
		t.Error("expected Mkdir error on NUL path")
	}
	if err := Mkdir("", StandardDirPerm); err == nil {
		t.Error("expected Mkdir error on empty path")
	}
	if _, err := MkdirTemp(badPath, "p-*"); err == nil {
		t.Error("expected MkdirTemp error on NUL dir")
	}
	if _, err := CreateTemp(badPath, "p-*"); err == nil {
		t.Error("expected CreateTemp error on NUL dir")
	}
	now := time.Now()
	if err := Chtimes(badPath, now, now); err == nil {
		t.Error("expected Chtimes error on NUL path")
	}
	if err := Chtimes("", now, now); err == nil {
		t.Error("expected Chtimes error on empty path")
	}

	validFile := filepath.Join(tmpDir, "valid.txt")
	if err := WriteStandardFile(validFile, []byte("ok")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	if err := Link(badPath, filepath.Join(tmpDir, "l1")); err == nil {
		t.Error("expected Link error on NUL oldname")
	}
	if err := Link(validFile, badPath); err == nil {
		t.Error("expected Link error on NUL newname")
	}
	if err := Link("", filepath.Join(tmpDir, "l2")); err == nil {
		t.Error("expected Link error on empty oldname")
	}
	if err := Symlink(validFile, badPath); err == nil {
		t.Error("expected Symlink error on NUL newname")
	}
	if err := Symlink(validFile, ""); err == nil {
		t.Error("expected Symlink error on empty newname")
	}
	if _, err := Readlink(badPath); err == nil {
		t.Error("expected Readlink error on NUL path")
	}
	if _, err := Readlink(""); err == nil {
		t.Error("expected Readlink error on empty path")
	}
	if _, err := OpenFile(badPath, O_RDONLY, 0); err == nil {
		t.Error("expected OpenFile error on NUL path")
	}
	if _, err := OpenFile("", O_RDONLY, 0); err == nil {
		t.Error("expected OpenFile error on empty path")
	}
	if err := RemoveAll(badPath); err == nil {
		t.Error("expected RemoveAll error on NUL path")
	}
	if err := Rename(badPath, filepath.Join(tmpDir, "r1")); err == nil {
		t.Error("expected Rename error on NUL oldPath")
	}
	if err := Rename(validFile, badPath); err == nil {
		t.Error("expected Rename error on NUL newPath")
	}
	if err := Rename("", filepath.Join(tmpDir, "r2")); err == nil {
		t.Error("expected Rename error on empty oldPath")
	}
	if _, err := Lstat(badPath); err == nil {
		t.Error("expected Lstat error on NUL path")
	}
	if _, err := Lstat(""); err == nil {
		t.Error("expected Lstat error on empty path")
	}
	if _, err := Stat(badPath); err == nil {
		t.Error("expected Stat error on NUL path")
	}
	if _, err := Stat(""); err == nil {
		t.Error("expected Stat error on empty path")
	}
	if _, err := ReadDir(badPath); err == nil {
		t.Error("expected ReadDir error on NUL path")
	}
	if _, err := ReadDir(""); err == nil {
		t.Error("expected ReadDir error on empty path")
	}
	if Exists(badPath) {
		t.Error("expected Exists false on NUL path")
	}

	// RemoveFileIfExists returns non-IsNotExist error when removing a non-empty directory.
	nonEmptyDir := filepath.Join(tmpDir, "nonempty")
	if err := MkdirAll(nonEmptyDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := WriteStandardFile(filepath.Join(nonEmptyDir, "child.txt"), []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile child: %v", err)
	}
	if err := RemoveFileIfExists(nonEmptyDir); err == nil {
		t.Error("expected RemoveFileIfExists error on non-empty directory")
	}
}

func TestFileutilEdge_DurableAtomicJSONAndAppendErrors(t *testing.T) {
	tmpDir := t.TempDir()

	// File acting as parent directory triggers MkdirAll failure.
	blocker := filepath.Join(tmpDir, "blocker-file")
	if err := WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile blocker: %v", err)
	}

	if err := WriteDurableFile(filepath.Join(blocker, "child.txt"), []byte("a"), StandardFilePerm); err == nil {
		t.Error("expected WriteDurableFile error when parent is a file")
	}
	if err := WriteSecureJSONIndent(filepath.Join(blocker, "child.json"), map[string]string{"k": "v"}); err == nil {
		t.Error("expected WriteSecureJSONIndent error when parent is a file")
	}
	if err := WriteSecureJSONIndent(filepath.Join(tmpDir, "bad.json"), make(chan int)); err == nil {
		t.Error("expected WriteSecureJSONIndent error on unmarshalable value")
	}
	if err := AppendJSONLine(filepath.Join(blocker, "log.jsonl"), map[string]string{"k": "v"}); err == nil {
		t.Error("expected AppendJSONLine error when parent is a file")
	}

	// Target is a non-empty directory -> triggers Rename error in WriteDurableFile and WriteFileAtomic,
	// and OpenAppend error in AppendJSONLine.
	targetDir := filepath.Join(tmpDir, "target-dir")
	if err := MkdirAll(targetDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll targetDir: %v", err)
	}
	if err := WriteStandardFile(filepath.Join(targetDir, "keep.txt"), []byte("k")); err != nil {
		t.Fatalf("WriteStandardFile keep: %v", err)
	}
	if err := WriteDurableFile(targetDir, []byte("data"), StandardFilePerm); err == nil {
		t.Error("expected WriteDurableFile error when target is a non-empty directory")
	}
	if err := WriteFileAtomic(targetDir, []byte("data"), StandardFilePerm); err == nil {
		t.Error("expected WriteFileAtomic error when target is a non-empty directory")
	}
	if err := WriteFileAtomic(filepath.Join(tmpDir, "missing-parent", "out.txt"), []byte("data"), StandardFilePerm); err == nil {
		t.Error("expected WriteFileAtomic error when parent directory does not exist")
	}
	if err := AppendJSONLine(targetDir, map[string]string{"k": "v"}); err == nil {
		t.Error("expected AppendJSONLine error when target is a directory")
	}

	// Read-only directory triggers CreateTemp error in WriteDurableFile.
	roDir := filepath.Join(tmpDir, "ro-dir")
	if err := MkdirAll(roDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll roDir: %v", err)
	}
	if err := Chmod(roDir, 0o500); err != nil {
		t.Fatalf("Chmod roDir: %v", err)
	}
	t.Cleanup(func() {
		_ = Chmod(roDir, StandardDirPerm)
	})
	if err := WriteDurableFile(filepath.Join(roDir, "file.txt"), []byte("x"), StandardFilePerm); err == nil {
		t.Error("expected WriteDurableFile error in read-only directory")
	}
}

func TestFileutilEdge_EnsureSymlinkCases(t *testing.T) {
	tmpDir := t.TempDir()

	// Parent is a regular file -> EnsureDir error.
	blocker := filepath.Join(tmpDir, "blocker")
	if err := WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile blocker: %v", err)
	}
	if _, err := EnsureSymlink(filepath.Join(blocker, "link"), blocker); err == nil {
		t.Error("expected EnsureSymlink error when parent dir cannot be created")
	}

	// Target and link in same directory -> creates relative symlink and is idempotent on second call.
	binDir := filepath.Join(tmpDir, "bin")
	if err := MkdirAll(binDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll binDir: %v", err)
	}
	targetA := filepath.Join(binDir, "target-a")
	targetB := filepath.Join(binDir, "target-b")
	if err := WriteExecutableFile(targetA, []byte("#!/bin/sh\n")); err != nil {
		t.Fatalf("WriteExecutableFile targetA: %v", err)
	}
	if err := WriteExecutableFile(targetB, []byte("#!/bin/sh\n")); err != nil {
		t.Fatalf("WriteExecutableFile targetB: %v", err)
	}

	linkPath := filepath.Join(binDir, "my-link")
	got1, err := EnsureSymlink(linkPath, targetA)
	if err != nil {
		t.Fatalf("EnsureSymlink create: %v", err)
	}
	if got1 == "" {
		t.Fatal("expected non-empty resolved link path")
	}
	// Second call hits existing matching relative symlink fast-path.
	got2, err := EnsureSymlink(linkPath, targetA)
	if err != nil {
		t.Fatalf("EnsureSymlink idempotent: %v", err)
	}
	if got2 != got1 {
		t.Errorf("expected same link path %q, got %q", got1, got2)
	}
	// Retarget to targetB -> removes old symlink and replaces it.
	if _, err := EnsureSymlink(linkPath, targetB); err != nil {
		t.Fatalf("EnsureSymlink retarget: %v", err)
	}
	dest, err := Readlink(linkPath)
	if err != nil || dest != "target-b" {
		t.Errorf("expected relative link to target-b, got %q (err=%v)", dest, err)
	}

	// Existing regular file at linkPath is returned unmodified.
	regFile := filepath.Join(binDir, "regular")
	if err := WriteStandardFile(regFile, []byte("keep")); err != nil {
		t.Fatalf("WriteStandardFile regular: %v", err)
	}
	gotReg, err := EnsureSymlink(regFile, targetA)
	if err != nil {
		t.Fatalf("EnsureSymlink existing regular file: %v", err)
	}
	if gotReg != regFile {
		t.Errorf("expected %q returned unmodified, got %q", regFile, gotReg)
	}

	// Symlink creation failure in read-only dir with missing target exercises all fallbacks and error return.
	roDir := filepath.Join(tmpDir, "ro-link-dir")
	if err := MkdirAll(roDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll ro-link-dir: %v", err)
	}
	if err := Chmod(roDir, 0o500); err != nil {
		t.Fatalf("Chmod ro-link-dir: %v", err)
	}
	t.Cleanup(func() {
		_ = Chmod(roDir, StandardDirPerm)
	})
	if _, err := EnsureSymlink(filepath.Join(roDir, "cant-create"), filepath.Join(tmpDir, "missing-target")); err == nil {
		t.Error("expected EnsureSymlink error in read-only directory")
	}
}

func TestFileutilEdge_IOMetricsAndRepoGuardAndScannerDepth(t *testing.T) {
	// RegisterIOCallback(nil) returns safe no-op unregister func.
	unreg := RegisterIOCallback(nil)
	unreg()

	if got := opIndex(IOOp("unknown-op")); got != 0 {
		t.Errorf("expected opIndex(unknown)=0, got %d", got)
	}
	if got := classIndex(PathClass("unknown-class")); got != 3 {
		t.Errorf("expected classIndex(unknown)=3, got %d", got)
	}

	// Repo write guard branches.
	guardRepoMutation("")
	tmpDir := t.TempDir()
	fakeRepo := filepath.Join(tmpDir, "repo")
	fakeTestRoot := filepath.Join(tmpDir, "testroot")
	if err := MkdirAll(filepath.Join(fakeRepo, ".zqk", "process"), StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll fakeRepo: %v", err)
	}
	if err := MkdirAll(fakeTestRoot, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll fakeTestRoot: %v", err)
	}

	if err := ValidateNoRepoStateMutation("", fakeRepo, ""); err != nil {
		t.Errorf("expected nil for empty targetPath, got %v", err)
	}
	if err := ValidateNoRepoStateMutation(filepath.Join(fakeRepo, ".zqk", "x"), "", ""); err != nil {
		t.Errorf("expected nil for empty repoRoot, got %v", err)
	}
	if err := ValidateNoRepoStateMutation(filepath.Join(fakeTestRoot, ".zqk", "x"), fakeRepo, fakeTestRoot); err != nil {
		t.Errorf("expected nil for target inside testRoot, got %v", err)
	}
	if err := ValidateNoRepoStateMutation(filepath.Join(fakeRepo, "README.md"), fakeRepo, ""); err != nil {
		t.Errorf("expected nil for unprotected repo path, got %v", err)
	}
	for _, protected := range []string{
		filepath.Join(fakeRepo, ".zqk", "process", "obj.yaml"),
		filepath.Join(fakeRepo, ".zqk", "state.json"),
		filepath.Join(fakeRepo, ".zqk-state", "x"),
		filepath.Join(fakeRepo, "docs", "process", "x.md"),
	} {
		err := ValidateNoRepoStateMutation(protected, fakeRepo, "")
		if err == nil || !strings.Contains(err.Error(), "test isolation violation") {
			t.Errorf("expected isolation violation for %s, got %v", protected, err)
		}
	}

	if root := findWorkspaceRoot(filepath.Join(fakeRepo, ".zqk", "process")); root != fakeRepo {
		t.Errorf("expected findWorkspaceRoot=%q, got %q", fakeRepo, root)
	}
	// Directory outside any .zqk workspace walks up to filesystem root and returns "".
	outside := t.TempDir()
	if root := findWorkspaceRoot(outside); root != "" && root != fakeRepo {
		// On systems where /tmp itself doesn't have .zqk, root should be "".
		if _, err := os.Stat(filepath.Join(root, ".zqk")); err != nil {
			t.Errorf("unexpected workspace root %q without .zqk", root)
		}
	}

	// Scanner depth limit (>3 levels deep must be skipped).
	scanRoot := t.TempDir()
	tooDeep := filepath.Join(scanRoot, "a", "b", "c", "d")
	if err := MkdirAll(tooDeep, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll tooDeep: %v", err)
	}
	if err := WriteStandardFile(filepath.Join(tooDeep, "mcp.json"), []byte("{}")); err != nil {
		t.Fatalf("WriteStandardFile deep mcp.json: %v", err)
	}
	matches := FindFiles([]string{scanRoot}, map[string]string{"mcp.json": "mcp"})
	if len(matches) != 0 {
		t.Errorf("expected 0 matches beyond depth limit, got %+v", matches)
	}
}
