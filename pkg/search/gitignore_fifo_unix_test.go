//go:build !windows

package search

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSearchSkipsFIFOPathWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	if err := fileutil.EnsureDir(srcDir); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("needle\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	fifoPath := filepath.Join(srcDir, "fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	// Direct target -p src/fifo must not hang and must return zero matches.
	if !IsBinaryFile(fifoPath) {
		t.Fatalf("expected IsBinaryFile(fifo) to return true without blocking")
	}
	eng := NewEngine(root)
	res, err := eng.Search(context.Background(), SearchOptions{Query: "needle", Path: fifoPath})
	if err != nil {
		t.Fatalf("Search(fifo) returned error: %v", err)
	}
	if len(res.Matches) != 0 {
		t.Fatalf("expected 0 matches on FIFO path, got %d", len(res.Matches))
	}

	// Directory walk containing FIFO must also succeed and return src/a.txt.
	resDir, err := eng.Search(context.Background(), SearchOptions{Query: "needle", Path: srcDir})
	if err != nil {
		t.Fatalf("Search(srcDir with fifo) returned error: %v", err)
	}
	if len(resDir.Matches) != 1 {
		t.Fatalf("expected 1 match from src/a.txt alongside FIFO, got %d", len(resDir.Matches))
	}
}
