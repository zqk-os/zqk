package ossharness

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfilePathRejectsEmptyAndUnsanitizedSeats(t *testing.T) {
	t.Parallel()
	for _, seat := range []string{"", "  ", "OSS-Ollama", "oss ollama"} {
		if path, err := ProfilePath(t.TempDir(), seat); !errors.Is(err, ErrInvalidSeat) {
			t.Fatalf("ProfilePath(%q) = %q, %v; want ErrInvalidSeat", seat, path, err)
		}
	}
	if _, err := ReadProfile(t.TempDir(), "../escape"); !errors.Is(err, ErrInvalidSeat) {
		t.Fatalf("ReadProfile bad seat err = %v, want ErrInvalidSeat", err)
	}
}

func TestWriteProfileFailsWhenStateDirIsBlocked(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	blocker := filepath.Join(root, ".zqk")
	if err := fileutil.WriteSecureFile(blocker, []byte("not a directory\n")); err != nil {
		t.Fatalf("seed blocker: %v", err)
	}
	_, err := WriteProfile(root, Profile{SeatID: "oss-ollama"})
	if err == nil || !strings.Contains(err.Error(), "create harness profile directory") {
		t.Fatalf("WriteProfile err = %v, want create-directory failure", err)
	}
}

// ollamaProfilePath returns a fresh project root and the oss-ollama profile path under it.
func ollamaProfilePath(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	path, err := ProfilePath(root, "oss-ollama")
	if err != nil {
		t.Fatalf("ProfilePath: %v", err)
	}
	return root, path
}

func TestWriteProfileFailsWhenProfilePathIsDirectory(t *testing.T) {
	t.Parallel()
	root, path := ollamaProfilePath(t)
	if err := fileutil.EnsureDir(path); err != nil {
		t.Fatalf("seed directory at profile path: %v", err)
	}
	_, err := WriteProfile(root, Profile{SeatID: "oss-ollama"})
	if err == nil || !strings.Contains(err.Error(), "write harness profile") {
		t.Fatalf("WriteProfile err = %v, want write failure", err)
	}
}

func TestReadProfileRejectsCorruptJSON(t *testing.T) {
	t.Parallel()
	root, path := ollamaProfilePath(t)
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		t.Fatalf("seed dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(path, []byte("{not json")); err != nil {
		t.Fatalf("seed corrupt profile: %v", err)
	}
	p, err := ReadProfile(root, "oss-ollama")
	if err == nil || !strings.Contains(err.Error(), "parse harness profile") {
		t.Fatalf("ReadProfile = %+v, %v; want parse failure", p, err)
	}
}
