package migration

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHashMigration_PreservesHashFilesWhenRegistryLoadFailsAndNilLoggerVerboseSafe(t *testing.T) {
	root := t.TempDir()
	kindDir := filepath.Join(root, "backlog_items")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	hashFile := filepath.Join(kindDir, "BLI-1.yaml.hash")
	if err := fileutil.WriteFile(hashFile, []byte("deadbeef\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write hash file: %v", err)
	}
	// Place a directory at the hash index path (.backlog_item.hashes) so registry.Load() fails.
	indexPath := filepath.Join(kindDir, ".backlog_item.hashes")
	if err := fileutil.MkdirAll(indexPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blocker: %v", err)
	}

	hm := NewHashMigration(root)
	hm.SetVerbose(true)
	hm.SetLogger(nil) // Must not panic when verbose=true and logger=nil.

	res, err := hm.Migrate(false)
	if err != nil {
		t.Fatalf("Migrate returned unexpected top-level error: %v", err)
	}
	if len(res.Errors) == 0 {
		t.Fatalf("expected error when hash index cannot be loaded")
	}
	if res.HashesMigrated != 0 {
		t.Fatalf("expected 0 hashes migrated when registry failed, got %d", res.HashesMigrated)
	}
	if _, statErr := fileutil.Stat(hashFile); statErr != nil {
		t.Fatalf("expected original .hash file to be preserved on registry failure, got %v", statErr)
	}
}

func TestVerifyHash_ConstantTimeMatchAndMismatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "obj.yaml")
	data := []byte("id: BLI-1\n")
	if err := fileutil.WriteFile(p, data, paths.FilePerm600); err != nil {
		t.Fatalf("write: %v", err)
	}
	want := storage.CalculateSHA256Hash(data)
	ok, err := VerifyHash(p, want)
	if err != nil || !ok {
		t.Fatalf("expected VerifyHash match, got ok=%v err=%v", ok, err)
	}
	ok, err = VerifyHash(p, "0000")
	if err != nil || ok {
		t.Fatalf("expected VerifyHash mismatch, got ok=%v err=%v", ok, err)
	}
}
