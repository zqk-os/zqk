package operational

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm700); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return p
}

func TestGetInternalCountByKindBranches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test helper requires unix")
	}
	dir := t.TempDir()

	t.Run("valid_json_default_timeout", func(t *testing.T) {
		bin := writeExecutableScript(t, dir, "ok-zqk", "#!/bin/sh\nprintf '{\"counts_by_kind\":{\"goal\":3},\"total_objects\":3}'\n")
		byKind, total, err := getInternalCountByKind(context.Background(), dir, bin, 0)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if total != 3 || byKind["goal"] != 3 {
			t.Fatalf("unexpected result: total=%d byKind=%v", total, byKind)
		}
	})

	t.Run("null_counts_map_initialized", func(t *testing.T) {
		bin := writeExecutableScript(t, dir, "null-zqk", "#!/bin/sh\nprintf '{\"counts_by_kind\":null,\"total_objects\":0}'\n")
		byKind, total, err := getInternalCountByKind(context.Background(), dir, bin, 5*time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if total != 0 || byKind == nil {
			t.Fatalf("expected non-nil empty map, got total=%d byKind=%#v", total, byKind)
		}
	})

	t.Run("invalid_json", func(t *testing.T) {
		bin := writeExecutableScript(t, dir, "badjson-zqk", "#!/bin/sh\nprintf 'not-json'\n")
		_, _, err := getInternalCountByKind(context.Background(), dir, bin, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "parse internal count output") {
			t.Fatalf("expected parse error, got %v", err)
		}
	})

	t.Run("nonzero_exit", func(t *testing.T) {
		bin := writeExecutableScript(t, dir, "fail-zqk", "#!/bin/sh\necho boom >&2\nexit 1\n")
		_, _, err := getInternalCountByKind(context.Background(), dir, bin, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected exec error with output, got %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		bin := writeExecutableScript(t, dir, "slow-zqk", "#!/bin/sh\nsleep 2\n")
		_, _, err := getInternalCountByKind(context.Background(), dir, bin, 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), internalCountTimeoutError) {
			t.Fatalf("expected timeout error, got %v", err)
		}
	})
}

func TestFilesystemSnapshotEdgeCasesAndCancellation(t *testing.T) {
	t.Run("validation_errors", func(t *testing.T) {
		if _, err := RunFilesystemProjectSnapshot(context.Background(), "", FSSnapshotScopeFull); err == nil {
			t.Fatalf("expected error for empty root")
		}
		if _, err := RunFilesystemProjectSnapshot(context.Background(), filepath.Join(t.TempDir(), "missing"), FSSnapshotScopeFull); err == nil {
			t.Fatalf("expected error for missing root")
		}
		fileRoot := filepath.Join(t.TempDir(), "notadir")
		if err := fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644); err != nil {
			t.Fatalf("write fileRoot: %v", err)
		}
		if _, err := RunFilesystemProjectSnapshot(context.Background(), fileRoot, FSSnapshotScopeFull); err == nil {
			t.Fatalf("expected error for file root")
		}
		if _, err := RunFilesystemProjectSnapshot(context.Background(), t.TempDir(), FilesystemSnapshotScope("bogus")); err == nil {
			t.Fatalf("expected error for invalid scope")
		}
	})

	t.Run("symlinks_skipdirs_appledouble_and_multiple_buckets", func(t *testing.T) {
		root := t.TempDir()
		// Root files: regular, no-ext, symlink
		if err := fileutil.WriteFile(filepath.Join(root, "README"), []byte("hello"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(root, "go.mod"), []byte("module test\n"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Symlink(filepath.Join(root, "go.mod"), filepath.Join(root, "link.mod")); err != nil {
			t.Fatal(err)
		}

		// .zqk with multiple files in same child dir, skipped dir, symlink dir, appledouble, symlink file
		zqkLogs := filepath.Join(root, paths.ProjectDataDir, "logs")
		if err := fileutil.MkdirAll(zqkLogs, paths.FilePerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(zqkLogs, "a.log"), []byte("111"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(zqkLogs, "b.log"), []byte("2222"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(zqkLogs, "._a.log"), []byte("appledouble"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Symlink(filepath.Join(zqkLogs, "a.log"), filepath.Join(zqkLogs, "sym.log")); err != nil {
			t.Fatal(err)
		}
		skippedInZqk := filepath.Join(root, paths.ProjectDataDir, "node_modules")
		if err := fileutil.MkdirAll(skippedInZqk, paths.FilePerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(skippedInZqk, "ignored.js"), []byte("skip"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		// Nested skipped dir and symlink dir inside sub/
		subDir := filepath.Join(root, "sub")
		if err := fileutil.MkdirAll(filepath.Join(subDir, "node_modules"), paths.FilePerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(subDir, "node_modules", "x.js"), []byte("skip"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(subDir, "one.go"), []byte("package a"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(subDir, "two.go"), []byte("package a"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Symlink(zqkLogs, filepath.Join(subDir, "symdir")); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.Symlink(zqkLogs, filepath.Join(root, paths.ProjectDataDir, "symlogs")); err != nil {
			t.Fatal(err)
		}

		// Empty scope defaults to full
		snap, err := RunFilesystemProjectSnapshot(context.Background(), root, "")
		if err != nil {
			t.Fatalf("full snapshot failed: %v", err)
		}
		if snap.SnapshotScope != string(FSSnapshotScopeFull) {
			t.Fatalf("expected full scope, got %q", snap.SnapshotScope)
		}
		if snap.ZqkByChild["logs"] == nil || snap.ZqkByChild["logs"].Files != 2 {
			t.Fatalf("expected 2 regular files in .zqk/logs, got %+v", snap.ZqkByChild["logs"])
		}
		if snap.ByTopLevel["sub"] == nil || snap.ByTopLevel["sub"].Files != 2 {
			t.Fatalf("expected 2 regular files in sub, got %+v", snap.ByTopLevel["sub"])
		}

		// Narrow zqk scope with fanout (hits skipped/symlink child dirs)
		zqkSnap, err := RunFilesystemProjectSnapshot(context.Background(), root, FSSnapshotScopeZqk)
		if err != nil {
			t.Fatalf("zqk snapshot failed: %v", err)
		}
		if zqkSnap.TotalFiles != 2 {
			t.Fatalf("expected 2 files in zqk scope, got %d", zqkSnap.TotalFiles)
		}

		// Non-dir docs file in fanout returns empty cleanly
		if err := fileutil.WriteFile(filepath.Join(root, paths.DocsDir), []byte("file"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		docsSnap, err := RunFilesystemProjectSnapshot(context.Background(), root, FSSnapshotScopeDocs)
		if err != nil {
			t.Fatalf("docs snapshot failed: %v", err)
		}
		if docsSnap.TotalFiles != 0 {
			t.Fatalf("expected 0 files when docs is regular file, got %d", docsSnap.TotalFiles)
		}
	})

	t.Run("cancelled_context_waits_for_workers_cleanly", func(t *testing.T) {
		root := t.TempDir()
		for _, d := range []string{"a", "b", "c", "d"} {
			sub := filepath.Join(root, d)
			if err := fileutil.MkdirAll(sub, paths.FilePerm755); err != nil {
				t.Fatal(err)
			}
			if err := fileutil.WriteFile(filepath.Join(sub, "f.txt"), []byte("data"), paths.FilePerm644); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := RunFilesystemProjectSnapshot(ctx, root, FSSnapshotScopeFull)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		// Also test cancellation with narrow scope (skips root files loop, hits walkRoots loop)
		zqkDir := filepath.Join(root, paths.ProjectDataDir, "logs")
		if err := fileutil.MkdirAll(zqkDir, paths.FilePerm755); err != nil {
			t.Fatal(err)
		}
		_, err = RunFilesystemProjectSnapshot(ctx, root, FSSnapshotScopeZqk)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for narrow scope, got %v", err)
		}
	})
}
