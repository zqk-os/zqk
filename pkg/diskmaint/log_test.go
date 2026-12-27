package diskmaint

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAppendLog_ReportsUnwritableLogLocations(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	rep := &Report{RunID: "r1", Categories: []CategoryResult{{Category: CategoryScratch}}}
	for name, path := range map[string]string{
		"parent is a file":   filepath.Join(blocker, "logs", "disk.jsonl"),
		"log is a directory": root,
	} {
		if err := AppendLog(path, rep, testNow); err == nil {
			t.Errorf("%s: AppendLog(%s) succeeded", name, path)
		}
	}
	if data, err := fileutil.ReadFile(blocker); err != nil || string(data) != "x" {
		t.Fatalf("blocking file changed: %q %v", data, err)
	}
}

func TestCloseAfterError_KeepsWriteErrorUnlessCloseFails(t *testing.T) {
	f, err := fileutil.OpenAppend(filepath.Join(t.TempDir(), "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("disk full")
	if got := closeAfterError(f, writeErr); !errors.Is(got, writeErr) {
		t.Fatalf("first close: got %v, want the write error", got)
	}
	if got := closeAfterError(f, writeErr); !errors.Is(got, fs.ErrClosed) {
		t.Fatalf("second close: got %v, want the close error", got)
	}
}
