package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDataLoader_ParseFieldStringsSkipsBlankKeys(t *testing.T) {
	got := ParseFieldStrings([]string{"=val", "   =val", "title=hello", " status =open"})
	if _, exists := got[""]; exists {
		t.Fatal("blank key should not be inserted")
	}
	if got["title"] != "hello" || got["status"] != "open" {
		t.Fatalf("unexpected parsed fields: %+v", got)
	}
}

func TestDataLoader_NilLoggerSafe(t *testing.T) {
	if _, _, err := LoadObjectDataFromString("title: ok\n", nil); err != nil {
		t.Fatalf("LoadObjectDataFromString with nil logger failed: %v", err)
	}
	if _, _, err := LoadObjectDataFromString(":::bad: [", nil); err == nil {
		t.Fatal("expected parse error for invalid YAML")
	}

	tmp := filepath.Join(t.TempDir(), "obj.yaml")
	if err := fileutil.WriteFile(tmp, []byte("title: file-ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if data, _, err := LoadObjectDataFromFile(tmp, nil); err != nil || data["title"] != "file-ok" {
		t.Fatalf("LoadObjectDataFromFile with nil logger = (%+v, %v)", data, err)
	}
	if _, _, err := LoadObjectDataFromFile(filepath.Join(t.TempDir(), "missing.yaml"), nil); err == nil {
		t.Fatal("expected read error for missing file")
	}
}

func TestDataLoader_StdinNilClosedAndValidPipe(t *testing.T) {
	origStdin := os.Stdin
	defer func() { os.Stdin = origStdin }()

	// Case 1: os.Stdin == nil
	os.Stdin = nil
	if _, _, err := LoadObjectDataFromStdin(nil); err == nil {
		t.Fatal("expected error when os.Stdin is nil")
	}

	// Case 2: closed pipe (Stat fails -> stat == nil, must not panic on stat.Mode())
	rClosed, wClosed, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	_ = rClosed.Close()
	_ = wClosed.Close()
	os.Stdin = rClosed
	if _, _, err := LoadObjectDataFromStdin(nil); err == nil {
		t.Fatal("expected error on closed stdin pipe")
	}

	// Case 3: valid piped YAML with nil logger
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	_, _ = w.Write([]byte("title: piped\n"))
	_ = w.Close()
	os.Stdin = r
	data, _, err := LoadObjectDataFromStdin(nil)
	_ = r.Close()
	if err != nil || data["title"] != "piped" {
		t.Fatalf("LoadObjectDataFromStdin valid pipe = (%+v, %v)", data, err)
	}
}
