package healthchk

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadIDsFromFile_TrimsYAMLAndSkipsComments(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "ids.yaml")
	if err := fileutil.WriteFile(yamlPath, []byte("- \"  mon-a  \"\n- \"   \"\n- mon-b\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	got, err := readIDsFromFile(yamlPath)
	if err != nil {
		t.Fatalf("readIDsFromFile yaml failed: %v", err)
	}
	if len(got) != 2 || got[0] != "mon-a" || got[1] != "mon-b" {
		t.Fatalf("expected [mon-a mon-b], got %v", got)
	}

	plainPath := filepath.Join(dir, "ids.txt")
	if err := fileutil.WriteFile(plainPath, []byte("# comment line\nmon-1\n\n# another\n- mon-2\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	got, err = readIDsFromFile(plainPath)
	if err != nil {
		t.Fatalf("readIDsFromFile plain failed: %v", err)
	}
	if len(got) != 2 || got[0] != "mon-1" || got[1] != "mon-2" {
		t.Fatalf("expected [mon-1 mon-2], got %v", got)
	}
}
