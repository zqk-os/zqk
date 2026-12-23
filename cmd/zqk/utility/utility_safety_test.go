package utility

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCollectFilesByKind_SkipsSymlinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindBacklogItem))
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(kindDir, "BLI-001.yaml")
	if err := fileutil.WriteFile(realFile, []byte("id: BLI-001\nkind: backlog_item\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := fileutil.WriteFile(outside, []byte("id: BLI-999\nkind: backlog_item\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := os.Symlink(outside, filepath.Join(kindDir, "BLI-LINK.yaml")); err != nil {
		t.Fatalf("failed to create symlink fixture: %v", err)
	}

	files, errs := collectFilesByKind(root, objects.KindBacklogItem, logging.GetLoggerFromProfile("system"), true)
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "BLI-001.yaml" {
		t.Fatalf("expected only regular BLI-001.yaml (skipping symlink), got %v", files)
	}
}

func TestEnsurePrefixForKind_NilConfigGuard(t *testing.T) {
	t.Parallel()

	if ensurePrefixForKind(nil, "decision", "DEC-") {
		t.Fatal("expected false for nil config")
	}
}
