package filecas

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRebuildIndexFromDisk_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	var nilCAS *ContentAddressableStorage
	if _, err := nilCAS.RebuildIndexFromDisk(false); err == nil {
		t.Fatal("expected error for nil ContentAddressableStorage")
	}

	missingDir := filepath.Join(t.TempDir(), "missing_kind")
	cas := NewContentAddressableStorage(missingDir, "backlog_item")
	res, err := cas.RebuildIndexFromDisk(false)
	if err != nil {
		t.Fatalf("unexpected error for missing kind dir: %v", err)
	}
	if res.IndexedCount != 0 || res.FilesScanned != 0 {
		t.Fatalf("expected 0 indexed and 0 scanned for missing kind dir, got %+v", res)
	}
}

func TestRebuildIndexFromDisk_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	kindDir := filepath.Join(t.TempDir(), "backlog_items")
	bucketDir := filepath.Join(kindDir, "2026-12")
	if err := fileutil.MkdirAll(bucketDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	writeCAS := func(dir, content string) string {
		sum := sha256.Sum256([]byte(content))
		h := hex.EncodeToString(sum[:])
		if err := fileutil.WriteFile(filepath.Join(dir, h+".yaml"), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write cas yaml: %v", err)
		}
		return h
	}

	h1 := writeCAS(kindDir, "id: BLI-001\nkind: backlog_item\ntitle: First\n")
	h2 := writeCAS(bucketDir, "id: BLI-002\nkind: backlog_item\ntitle: Second\n")

	cas := NewContentAddressableStorage(kindDir, "backlog_item")
	if err := cas.index.SetMappings(map[string]string{"BLI-001": h1, "BLI-002": h2}, map[string]string{"BLI-002": "2026-12"}); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	// Delete .backlog_item.index to simulate missing index on a populated store.
	indexPath := filepath.Join(kindDir, ".backlog_item.index")
	if err := fileutil.RemoveFile(indexPath); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("remove index: %v", err)
	}

	// Dry-run must scan without writing .backlog_item.index.
	dryCAS := NewContentAddressableStorage(kindDir, "backlog_item")
	dryRes, err := dryCAS.RebuildIndexFromDisk(true)
	if err != nil {
		t.Fatalf("dry-run rebuild: %v", err)
	}
	if dryRes.IndexedCount != 2 || dryRes.FilesScanned != 2 {
		t.Fatalf("dry-run counts = %+v, want 2/2", dryRes)
	}
	if _, statErr := fileutil.Stat(indexPath); !fileutil.IsNotExist(statErr) {
		t.Fatalf("dry-run should not write %s", indexPath)
	}

	// Real rebuild restores .backlog_item.index and full lookup.
	rebuiltCAS := NewContentAddressableStorage(kindDir, "backlog_item")
	res, err := rebuiltCAS.RebuildIndexFromDisk(false)
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if res.IndexedCount != 2 || len(res.Hashes) != 2 {
		t.Fatalf("rebuild result = %+v, want 2 indexed and 2 hashes", res)
	}

	// Fresh CAS instance must see both objects via GetHashForID, ListIDs, and GetAllMappings.
	verifyCAS := NewContentAddressableStorage(kindDir, "backlog_item")
	ids, err := verifyCAS.ListIDs()
	if err != nil {
		t.Fatalf("ListIDs: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("ListIDs = %v, want 2 objects", ids)
	}
	for _, id := range []string{"BLI-001", "BLI-002"} {
		h, hErr := verifyCAS.GetHashForID(id)
		if hErr != nil || h == "" {
			t.Fatalf("GetHashForID(%s) failed after rebuild: hash=%q err=%v", id, h, hErr)
		}
	}

	// Also verify ListIDs auto-recovers even if .index is deleted again.
	if err := fileutil.RemoveFile(indexPath); err != nil {
		t.Fatalf("remove index second time: %v", err)
	}
	coldCAS := NewContentAddressableStorage(kindDir, "backlog_item")
	coldIDs, err := coldCAS.ListIDs()
	if err != nil || len(coldIDs) != 2 {
		t.Fatalf("cold ListIDs after deleting index = %v (err=%v), want 2", coldIDs, err)
	}
}

func TestRebuildIndexFromDisk_NegativeAdversarialBoundary_CorruptYAML(t *testing.T) {
	t.Parallel()

	kindDir := filepath.Join(t.TempDir(), "backlog_items")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	validData := []byte("id: BLI-VALID\nkind: backlog_item\ntitle: Valid\n")
	validSum := sha256.Sum256(validData)
	validHash := hex.EncodeToString(validSum[:])
	if err := fileutil.WriteFile(filepath.Join(kindDir, validHash+".yaml"), validData, paths.FilePerm644); err != nil {
		t.Fatalf("write valid yaml: %v", err)
	}

	// Corrupt YAML with 64-hex CAS filename.
	corruptName := strings.Repeat("a", 64) + ".yaml"
	corruptPath := filepath.Join(kindDir, corruptName)
	if err := fileutil.WriteFile(corruptPath, []byte("id: [unclosed\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt yaml: %v", err)
	}

	// YAML missing id field with 64-hex CAS filename.
	noIDName := strings.Repeat("b", 64) + ".yaml"
	noIDPath := filepath.Join(kindDir, noIDName)
	if err := fileutil.WriteFile(noIDPath, []byte("kind: backlog_item\ntitle: Missing ID\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write no-id yaml: %v", err)
	}

	cas := NewContentAddressableStorage(kindDir, "backlog_item")
	res, err := cas.RebuildIndexFromDisk(false)
	if err == nil {
		t.Fatal("expected error when corrupt CAS YAML files exist")
	}
	if !strings.Contains(err.Error(), "corrupt CAS YAML") {
		t.Fatalf("expected corrupt CAS YAML error, got: %v", err)
	}
	if res == nil || len(res.CorruptFiles) != 2 {
		t.Fatalf("expected 2 corrupt files recorded, got %+v", res)
	}
	if res.IndexedCount != 1 || res.Mappings["BLI-VALID"] != validHash {
		t.Fatalf("expected valid object BLI-VALID to still be indexed, got %+v", res)
	}
}
