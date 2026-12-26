package scanner

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingInfoDirEntry struct {
	name string
	mode fs.FileMode
	err  error
}

func (f failingInfoDirEntry) Name() string               { return f.name }
func (f failingInfoDirEntry) IsDir() bool                { return f.mode.IsDir() }
func (f failingInfoDirEntry) Type() fs.FileMode          { return f.mode.Type() }
func (f failingInfoDirEntry) Info() (fs.FileInfo, error) { return nil, f.err }

func TestYAMLScanner_WalkErrorPropagationAndBuildBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	blockerFile := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}

	// Scanning a path beneath a regular file triggers ENOTDIR (non-IsNotExist),
	// exercising visitWalkEntry error propagation and Scan's error wrap.
	scErr := NewYAMLScanner(filepath.Join(blockerFile, "child"))
	if files, err := scErr.Scan(); err == nil || len(files) != 0 {
		t.Fatalf("Scan(non-dir parent) = (%d, %v), want error", len(files), err)
	}

	sc := NewYAMLScanner(root)
	entry := failingInfoDirEntry{
		name: "BLI-001.yaml",
		mode: 0,
		err:  errors.New("stat failed"),
	}

	// Explicit non-IsNotExist walk error propagates directly.
	walkErr := errors.New("walk permission error")
	if _, _, err := sc.visitWalkEntry(root, filepath.Join(root, "a.yaml"), entry, walkErr); !errors.Is(err, walkErr) {
		t.Fatalf("visitWalkEntry(walkErr) = %v, want %v", err, walkErr)
	}

	// Relative root vs absolute path forces filepath.Rel error branch.
	if _, _, err := sc.visitWalkEntry("relative/root", filepath.Join(root, "BLI-001.yaml"), entry, nil); err == nil {
		t.Fatal("visitWalkEntry(relative root, abs path) expected filepath.Rel error, got nil")
	}

	// Failing DirEntry.Info() surfaces error in buildYAMLFile.
	if _, _, err := sc.buildYAMLFile(filepath.Join(root, "BLI-001.yaml"), entry); err == nil {
		t.Fatal("buildYAMLFile(failing Info) expected error, got nil")
	}

	// extractObjectID default branch preserves non-.yaml/.yml filenames unchanged.
	if got := sc.extractObjectID("OBJ-123.json"); got != "OBJ-123.json" {
		t.Fatalf("extractObjectID(OBJ-123.json) = %q, want OBJ-123.json", got)
	}
}
