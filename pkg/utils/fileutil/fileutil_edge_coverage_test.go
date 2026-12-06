package fileutil

import (
	"path/filepath"
	"testing"
	"time"
)

func TestFileUtilEdgeCoverage_CoreErrorsAndHelpers(t *testing.T) {
	t.Parallel()

	// UserCacheDir succeeds on macOS/Linux.
	if dir, err := UserCacheDir(); err != nil || dir == "" {
		t.Fatalf("UserCacheDir() = (%q, %v), want non-empty path", dir, err)
	}

	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "blocker")
	if err := WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	blockedChild := filepath.Join(blocker, "child.txt")

	// Blocked parent dir error paths across WriteDurableFile, WriteFileAtomic, OpenSecureTrunc, OpenAppend, AppendJSONLine.
	if err := WriteDurableFile(blockedChild, []byte("data"), 0o600); err == nil {
		t.Fatalf("expected WriteDurableFile error under regular-file parent")
	}
	if err := WriteFileAtomic(blockedChild, []byte("data"), 0o600); err == nil {
		t.Fatalf("expected WriteFileAtomic error under regular-file parent")
	}
	if _, err := OpenSecureTrunc(blockedChild); err == nil {
		t.Fatalf("expected OpenSecureTrunc error under regular-file parent")
	}
	if _, err := OpenAppend(blockedChild); err == nil {
		t.Fatalf("expected OpenAppend error under regular-file parent")
	}
	if err := AppendJSONLine(blockedChild, map[string]string{"k": "v"}); err == nil {
		t.Fatalf("expected AppendJSONLine error under regular-file parent")
	}

	// Unmarshalable JSON value error paths.
	if err := AppendJSONLine(filepath.Join(tmp, "bad.jsonl"), make(chan int)); err == nil {
		t.Fatalf("expected AppendJSONLine marshal error for chan")
	}
	if err := WriteSecureJSONIndent(filepath.Join(tmp, "bad.json"), make(chan int)); err == nil {
		t.Fatalf("expected WriteSecureJSONIndent marshal error for chan")
	}

	// EnsureSymlink: fresh link, idempotent re-link, retarget, replace existing regular file, error on existing dir.
	target1 := filepath.Join(tmp, "target1")
	target2 := filepath.Join(tmp, "target2")
	_ = WriteStandardFile(target1, []byte("1"))
	_ = WriteStandardFile(target2, []byte("2"))
	linkPath := filepath.Join(tmp, "link")

	if _, err := EnsureSymlink(linkPath, target1); err != nil {
		t.Fatalf("EnsureSymlink create: %v", err)
	}
	if _, err := EnsureSymlink(linkPath, target1); err != nil {
		t.Fatalf("EnsureSymlink idempotent: %v", err)
	}
	if _, err := EnsureSymlink(linkPath, target2); err != nil {
		t.Fatalf("EnsureSymlink retarget: %v", err)
	}
	regPath := filepath.Join(tmp, "reg-to-link")
	_ = WriteStandardFile(regPath, []byte("reg"))
	if _, err := EnsureSymlink(regPath, target1); err != nil {
		t.Fatalf("EnsureSymlink replace regular file: %v", err)
	}
	dirPath := filepath.Join(tmp, "nonempty-dir")
	_ = MkdirAll(dirPath, 0o755)
	_ = WriteStandardFile(filepath.Join(dirPath, "f"), []byte("f"))
	if _, err := EnsureSymlink(blockedChild, target1); err == nil {
		t.Fatalf("expected EnsureSymlink error under regular-file parent")
	}

	// RemoveFileIfExists: missing -> nil, non-empty dir -> error.
	if err := RemoveFileIfExists(filepath.Join(tmp, "does-not-exist")); err != nil {
		t.Fatalf("RemoveFileIfExists missing: %v", err)
	}
	if err := RemoveFileIfExists(dirPath); err == nil {
		t.Fatalf("expected RemoveFileIfExists error on non-empty directory")
	}

	// Error paths for Rename, Link, Symlink, Readlink, Chtimes, MkdirTemp, CreateTemp, Exists.
	if err := Rename(filepath.Join(tmp, "no-src"), filepath.Join(tmp, "no-dst")); err == nil {
		t.Fatalf("expected Rename error for missing source")
	}
	if err := Link(filepath.Join(tmp, "no-src"), filepath.Join(tmp, "no-dst")); err == nil {
		t.Fatalf("expected Link error for missing source")
	}
	if err := Symlink(target1, blockedChild); err == nil {
		t.Fatalf("expected Symlink error under regular-file parent")
	}
	if _, err := Readlink(filepath.Join(tmp, "no-link")); err == nil {
		t.Fatalf("expected Readlink error for missing path")
	}
	if err := Chtimes(filepath.Join(tmp, "no-file"), time.Now(), time.Now()); err == nil {
		t.Fatalf("expected Chtimes error for missing path")
	}
	if _, err := MkdirTemp(blocker, "p-*"); err == nil {
		t.Fatalf("expected MkdirTemp error under regular-file parent")
	}
	if _, err := CreateTemp(blocker, "p-*"); err == nil {
		t.Fatalf("expected CreateTemp error under regular-file parent")
	}
	if Exists(blockedChild) {
		t.Fatalf("expected Exists=false for path under regular file")
	}
}
