package operational

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeFakeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.DirPerm755); err != nil {
		t.Fatalf("WriteFile %s failed: %v", p, err)
	}
	return p
}

func TestGetInternalCountByKind_AllPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stubs require POSIX /bin/sh")
	}
	dir := t.TempDir()
	ctx := context.Background()

	// 1. Valid JSON payload + default timeout (<= 0).
	okScript := writeFakeScript(t, dir, "ok.sh", "#!/bin/sh\nprintf '{\"counts_by_kind\":{\"goal\":3},\"total_objects\":3}'\n")
	byKind, total, err := getInternalCountByKind(ctx, dir, okScript, 0)
	if err != nil {
		t.Fatalf("unexpected error on valid JSON: %v", err)
	}
	if total != 3 || byKind["goal"] != 3 {
		t.Fatalf("expected goal=3 total=3, got %v total=%d", byKind, total)
	}

	// 2. Null counts_by_kind initializes an empty non-nil map.
	nullMapScript := writeFakeScript(t, dir, "nullmap.sh", "#!/bin/sh\nprintf '{\"total_objects\":0}'\n")
	byKind, total, err = getInternalCountByKind(ctx, dir, nullMapScript, 5*time.Second)
	if err != nil {
		t.Fatalf("unexpected error on null counts_by_kind: %v", err)
	}
	if byKind == nil || total != 0 {
		t.Fatalf("expected non-nil empty map and total=0, got %v total=%d", byKind, total)
	}

	// 3. Invalid JSON triggers parse error.
	badJSONScript := writeFakeScript(t, dir, "badjson.sh", "#!/bin/sh\nprintf 'not-json'\n")
	if _, _, err := getInternalCountByKind(ctx, dir, badJSONScript, 5*time.Second); err == nil {
		t.Fatal("expected parse error for malformed JSON")
	}

	// 4. Non-zero exit triggers exec error.
	failScript := writeFakeScript(t, dir, "fail.sh", "#!/bin/sh\necho boom >&2\nexit 1\n")
	if _, _, err := getInternalCountByKind(ctx, dir, failScript, 5*time.Second); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected exec error containing boom, got %v", err)
	}

	// 5. Timeout triggers DeadlineExceeded error.
	slowScript := writeFakeScript(t, dir, "slow.sh", "#!/bin/sh\nsleep 2\n")
	if _, _, err := getInternalCountByKind(ctx, dir, slowScript, 50*time.Millisecond); err == nil {
		t.Fatal("expected timeout error from slow script")
	}
}

func TestFilesystemProjectSnapshot_EdgeAndErrorPaths(t *testing.T) {
	ctx := context.Background()

	// Empty root.
	if _, err := RunFilesystemProjectSnapshot(ctx, "", FSSnapshotScopeFull); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	// Nonexistent root.
	if _, err := RunFilesystemProjectSnapshot(ctx, filepath.Join(t.TempDir(), "missing"), FSSnapshotScopeFull); err == nil {
		t.Fatal("expected error for nonexistent projectRoot")
	}
	// File instead of directory.
	filePath := filepath.Join(t.TempDir(), "notadir.txt")
	if err := fileutil.WriteFile(filePath, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, err := RunFilesystemProjectSnapshot(ctx, filePath, FSSnapshotScopeFull); err == nil {
		t.Fatal("expected error when projectRoot is a regular file")
	}

	// Root with symlink file, regular file, and .zqk child directory; also test canceled ctx.
	root := t.TempDir()
	regFile := filepath.Join(root, "readme.md")
	if err := fileutil.WriteFile(regFile, []byte("hello"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := fileutil.Symlink(regFile, filepath.Join(root, "link.md")); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	zqkLogs := filepath.Join(root, ".zqk", "logs")
	if err := fileutil.MkdirAll(zqkLogs, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkLogs, "a.log"), []byte("1"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile log1 failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkLogs, "b.log"), []byte("2"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile log2 failed: %v", err)
	}

	snap, err := RunFilesystemProjectSnapshot(ctx, root, "")
	if err != nil {
		t.Fatalf("RunFilesystemProjectSnapshot failed: %v", err)
	}
	// Cache-hit branches on ensureTopLevel / ensureZqkChild.
	_ = snap.ensureTopLevel(".zqk")
	_ = snap.ensureTopLevel(".zqk")
	_ = snap.ensureZqkChild("logs")
	_ = snap.ensureZqkChild("logs")

	seg := newFsSegAgg()
	_ = seg.ensureTop("docs")
	_ = seg.ensureTop("docs")
	_ = seg.ensureZqkChild("logs")
	_ = seg.ensureZqkChild("logs")

	// Canceled context returns context.Canceled.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunFilesystemProjectSnapshot(cctx, root, FSSnapshotScopeFull); err == nil {
		t.Fatal("expected error for canceled context")
	}

	// countYAMLFilesInDir on nonexistent directory returns 0.
	if got := countYAMLFilesInDir(filepath.Join(root, "does-not-exist")); got != 0 {
		t.Fatalf("expected 0 YAML files for missing dir, got %d", got)
	}
}
