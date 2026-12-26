package diagnostics

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWithCreatedFileEnforcesOwnerOnly0600Permissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	dir := t.TempDir()
	outPath := filepath.Join(dir, "heap_dump.prof")
	if err := withCreatedFile(outPath, func(f *os.File, writer *diagnosticWriter) error {
		_, err := f.WriteString("profile-data")
		return err
	}); err != nil {
		t.Fatalf("withCreatedFile failed: %v", err)
	}

	info, err := fileutil.Stat(outPath)
	if err != nil {
		t.Fatalf("stat profile file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("expected profile dump permission %04o, got %04o", paths.FilePerm600, perm)
	}
}
