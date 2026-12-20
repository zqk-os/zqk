package storage_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStorageSynonymLoader_LoadFromFiles(t *testing.T) {
	tmpDir := t.TempDir()
	storage.MustEnsureProcessSpecsLayoutForTest(t, tmpDir)

	processDir := datacell.ProcessPrimaryDir(tmpDir)
	kindSynonymsDir := filepath.Join(processDir, "kind_synonyms")
	if err := fileutil.EnsureDir(kindSynonymsDir); err != nil {
		t.Fatalf("Failed to create test directories: %v", err)
	}

	testSynonyms := []struct {
		id         string
		targetKind string
		synonym    string
		priority   int
	}{
		{"SYN-001", "backlog_item", "bi", 10},
		{"SYN-002", "backlog_item", "bli", 5},
		{"SYN-003", "priority_plan", "pp", 10},
	}

	for _, ts := range testSynonyms {
		filePath := filepath.Join(kindSynonymsDir, ts.id+".yaml")
		priorityStr := "10"
		if ts.priority == 5 {
			priorityStr = "5"
		}
		content := `id: ` + ts.id + `
kind: kind_synonym
schema_version: "` + objects.DefaultSchemaVersion + `"
target_kind: ` + ts.targetKind + `
synonym: ` + ts.synonym + `
priority: ` + priorityStr + `
`
		if err := fileutil.WriteSecureFile(filePath, []byte(content)); err != nil {
			t.Fatalf("Failed to write test synonym file: %v", err)
		}
	}

	fos, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}

	defer func() { _ = fos.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		opts := storage.TempProjectTeardown(tmpDir, fos)
		if err := storage.RunProjectTestTeardown(opts); err != nil {
			t.Logf("project test teardown: %v", err)
		}
	})

	loader := storage.NewStorageSynonymLoader(fos)

	synonyms, err := loader.LoadSynonyms()
	if err != nil {
		t.Fatalf("LoadSynonyms() failed: %v", err)
	}

	if len(synonyms) != len(testSynonyms) {
		t.Errorf("LoadSynonyms() returned %d synonyms, want %d", len(synonyms), len(testSynonyms))
	}

	synonymMap := make(map[string]objects.SynonymData)
	for _, s := range synonyms {
		key := s.Kind + ":" + s.Synonym
		synonymMap[key] = s
	}

	for _, ts := range testSynonyms {
		key := ts.targetKind + ":" + ts.synonym
		syn, exists := synonymMap[key]
		if !exists {
			t.Errorf("Synonym %q for %q not found", ts.synonym, ts.targetKind)
			continue
		}
		if syn.Kind != ts.targetKind {
			t.Errorf("Synonym %q has kind %q, want %q", ts.synonym, syn.Kind, ts.targetKind)
		}
		if syn.Synonym != ts.synonym {
			t.Errorf("Synonym has value %q, want %q", syn.Synonym, ts.synonym)
		}
		if syn.Priority != ts.priority {
			t.Errorf("Synonym %q has priority %d, want %d", ts.synonym, syn.Priority, ts.priority)
		}
	}
}

func TestStorageSynonymLoader_EmptyStorage(t *testing.T) {
	tmpDir := t.TempDir()
	storage.MustEnsureProcessSpecsLayoutForTest(t, tmpDir)

	fos, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}

	defer func() { _ = fos.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		opts := storage.TempProjectTeardown(tmpDir, fos)
		if err := storage.RunProjectTestTeardown(opts); err != nil {
			t.Logf("project test teardown: %v", err)
		}
	})

	loader := storage.NewStorageSynonymLoader(fos)
	synonyms, err := loader.LoadSynonyms()
	if err != nil {
		t.Fatalf("LoadSynonyms() failed: %v", err)
	}

	if len(synonyms) != 0 {
		t.Errorf("LoadSynonyms() returned %d synonyms, want 0", len(synonyms))
	}
}

// TestStorageSynonymLoader_WithRealProjectData loads kind_synonym YAML copied from the repo into a temp root;
// storage is never opened on the live checkout.
func TestStorageSynonymLoader_WithRealProjectData(t *testing.T) {
	t.Skip("kind_synonym objects are no longer stored in the repo data, skipping test")
}
