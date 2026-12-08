package filecas

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileCAS_BlobLookupAndOneBlobGuards(t *testing.T) {
	// findCASBlobByFilename edge cases.
	if got := findCASBlobByFilename("", t.TempDir()); got != "" {
		t.Fatalf("expected empty for empty keeperBase, got %q", got)
	}
	if got := findCASBlobByFilename("a.yaml", filepath.Join(t.TempDir(), "nonexistent")); got != "" {
		t.Fatalf("expected empty for nonexistent kindDir, got %q", got)
	}

	kindDir := t.TempDir()
	hashA := strings.Repeat("1", 64)
	hashB := strings.Repeat("2", 64)
	t.Cleanup(func() {
		InvalidateCasHashFilePeekCache(hashA + ".yaml")
		InvalidateCasHashFilePeekCache(hashB + ".yaml")
	})
	bucketDir := filepath.Join(kindDir, "2026-12")
	if err := fileutil.MkdirAll(bucketDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bucket: %v", err)
	}
	directBlob := filepath.Join(kindDir, hashA+".yaml")
	bucketBlob := filepath.Join(bucketDir, hashB+".yaml")
	if err := fileutil.WriteFile(directBlob, []byte("id: \"OBJ-1\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write direct blob: %v", err)
	}
	if err := fileutil.WriteFile(bucketBlob, []byte("id: 'OBJ-1'\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write bucket blob: %v", err)
	}

	if got := findCASBlobByFilename(hashA+".yaml", kindDir); got != directBlob {
		t.Fatalf("findCASBlobByFilename direct = %q, want %q", got, directBlob)
	}
	if got := findCASBlobByFilename(hashB+".yaml", kindDir); got != bucketBlob {
		t.Fatalf("findCASBlobByFilename bucket = %q, want %q", got, bucketBlob)
	}

	// CasHashYAMLExists coverage.
	if CasHashYAMLExists(kindDir, "") {
		t.Fatal("expected false for empty hash")
	}
	if !CasHashYAMLExists(kindDir, hashA) {
		t.Fatal("expected true for direct hashA")
	}
	if !CasHashYAMLExists(kindDir, hashB) {
		t.Fatal("expected true for bucket hashB")
	}
	if CasHashYAMLExists(kindDir, strings.Repeat("c", 64)) {
		t.Fatal("expected false for missing hashC")
	}

	// ensureExactlyOneLiveCASBlob: empty args -> nil; missing keeper -> fail-closed error preserving siblings.
	if err := ensureExactlyOneLiveCASBlob("", hashA, kindDir); err != nil {
		t.Fatalf("empty objectID returned error: %v", err)
	}
	if err := ensureExactlyOneLiveCASBlob("OBJ-1", strings.Repeat("f", 64), kindDir); err == nil {
		t.Fatal("expected fail-closed error when keeper blob is missing")
	}
	// Both siblings preserved after fail-closed refusal.
	if !fileutil.Exists(directBlob) || !fileutil.Exists(bucketBlob) {
		t.Fatal("expected siblings to be preserved on missing keeper")
	}
	// With valid keeper hashA, extra bucketBlob is removed.
	if err := ensureExactlyOneLiveCASBlob("OBJ-1", hashA, kindDir); err != nil {
		t.Fatalf("ensureExactlyOneLiveCASBlob failed: %v", err)
	}
	if fileutil.Exists(bucketBlob) {
		t.Fatal("expected extra bucketBlob to be removed")
	}
	if !fileutil.Exists(directBlob) {
		t.Fatal("expected keeper directBlob to survive")
	}
}

func TestFileCAS_PeekMapsAndRetiredHelpers(t *testing.T) {
	dir := t.TempDir()
	hashD := strings.Repeat("4", 64)
	t.Cleanup(func() { InvalidateCasHashFilePeekCache(hashD + ".yaml") })
	p := filepath.Join(dir, hashD+".yaml")
	if err := fileutil.WriteFile(p, []byte("  nested: 1\nid: OBJ-SPACE # inline comment\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write peek file: %v", err)
	}
	InvalidateCasHashFilePeekCache(hashD + ".yaml")
	if !CasHashFilePeekContainsObjectID(p, "OBJ-SPACE") {
		t.Fatalf("expected OBJ-SPACE, got %q", CasHashFilePeekObjectID(p))
	}
	// Second call hits sync.Map cache.
	if got := CasHashFilePeekObjectID(p); got != "OBJ-SPACE" {
		t.Fatalf("cached peek = %q, want OBJ-SPACE", got)
	}
	if got := CasHashFilePeekObjectID(filepath.Join(dir, "missing.yaml")); got != "" {
		t.Fatalf("missing peek = %q, want empty", got)
	}

	// RemoveRetiredCASHashFileOnIDChange empty + real file.
	if err := RemoveRetiredCASHashFileOnIDChange(""); err != nil {
		t.Fatalf("empty retired path error: %v", err)
	}
	if err := RemoveRetiredCASHashFileOnIDChange(p); err != nil {
		t.Fatalf("RemoveRetiredCASHashFileOnIDChange: %v", err)
	}
	if fileutil.Exists(p) {
		t.Fatal("expected retired file to be removed")
	}

	// StringMapsEqual coverage.
	if !StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "1"}) {
		t.Fatal("expected equal maps")
	}
	if StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "1", "b": "2"}) {
		t.Fatal("expected unequal lengths")
	}
	if StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "2"}) {
		t.Fatal("expected unequal values")
	}
}
