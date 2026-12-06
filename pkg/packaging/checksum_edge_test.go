package packaging

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestComputeSHA256AndVerifyChecksum_ErrorAndTrimPaths(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.tar.gz")
	if _, err := ComputeSHA256(missing); err == nil {
		t.Fatal("expected error for missing file in ComputeSHA256")
	}
	if err := VerifyChecksum(missing, "deadbeef"); err == nil {
		t.Fatal("expected error for missing file in VerifyChecksum")
	}

	// Passing a directory triggers io.Copy read error on ComputeSHA256.
	if _, err := ComputeSHA256(t.TempDir()); err == nil {
		t.Fatal("expected read error when hashing a directory")
	}

	// Valid file: uppercase + whitespace-padded expected SHA succeeds; wrong SHA fails.
	sample := filepath.Join(t.TempDir(), "artifact.bin")
	if err := fileutil.WriteFile(sample, []byte("zqk release artifact payload"), paths.FilePerm600); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	sha, err := ComputeSHA256(sample)
	if err != nil {
		t.Fatalf("ComputeSHA256 failed: %v", err)
	}
	if err := VerifyChecksum(sample, "  "+strings.ToUpper(sha)+"\n"); err != nil {
		t.Fatalf("expected case-insensitive trimmed checksum match, got %v", err)
	}
	if err := VerifyChecksum(sample, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected mismatch error for wrong checksum")
	}
}
