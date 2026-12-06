package diskusage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestScan_IncludesDotDotPrefixedEntriesInsideRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dotDotDir := filepath.Join(root, "..data")
	if err := fileutil.MkdirAll(dotDotDir, paths.DirPerm750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dotDotDir, "..notes.txt"), []byte("hello world"), paths.FilePerm600); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := Scan(root, Options{MaxDepth: 2, IncludeFiles: true})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	foundDir := false
	foundFile := false
	for _, e := range res.Entries {
		if e.Path == "..data" && e.IsDir && e.Depth == 1 {
			foundDir = true
		}
		if e.Path == "..data/..notes.txt" && !e.IsDir && e.Depth == 2 {
			foundFile = true
		}
	}
	if !foundDir {
		t.Fatalf("expected ..data directory entry to be listed, got %+v", res.Entries)
	}
	if !foundFile {
		t.Fatalf("expected ..data/..notes.txt file entry to be listed, got %+v", res.Entries)
	}
}

func TestParseSize_RejectsInt64Overflow(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"99999999999999999999T",
		"10000000T",
		"9223372036854775808",
		"1e30",
	} {
		if n, err := ParseSize(raw); err == nil {
			t.Errorf("ParseSize(%q) = %d, want overflow error", raw, n)
		}
	}
}
