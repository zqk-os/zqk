package storage

import (
	"path/filepath"
	"slices"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBindReverseReferenceIndexDefersCacheLoad(t *testing.T) {
	root := t.TempDir()
	saved := NewReverseReferenceIndex()
	saved.AddReference("BLI-1", "REQ-1")
	if err := saved.SaveCache(root); err != nil {
		t.Fatalf("save cache: %v", err)
	}

	global := GetGlobalReverseReferenceIndex()
	project := GetReverseReferenceIndexForProject(root)
	t.Cleanup(func() {
		global.Clear()
		project.Clear()
		FlushReverseReferenceIndexPersist()
	})
	global.Clear()
	project.Clear()

	BindReverseReferenceIndexProjectRoot(root)
	if !project.deferredLoad.Load() {
		t.Fatalf("binding the project root should defer loading the reverse-reference cache")
	}
	if project.isReady.Load() {
		t.Fatalf("deferred reverse-reference cache was loaded during binding")
	}

	deps := project.GetDependents("REQ-1")
	if !slices.Contains(deps, "BLI-1") {
		t.Fatalf("dependents of REQ-1 = %v; want BLI-1 from the saved cache", deps)
	}
	if project.deferredLoad.Load() {
		t.Fatalf("deferred load remained pending after the index was used")
	}
	if _, err := fileutil.Stat(filepath.Join(root, ".zqk", "cache")); err != nil {
		t.Fatalf("cache directory: %v", err)
	}
}

func TestDeferredReverseReferenceIndexKeepsSavedReferencesOnMutation(t *testing.T) {
	root := t.TempDir()
	saved := NewReverseReferenceIndex()
	saved.AddReference("BLI-1", "REQ-1")
	if err := saved.SaveCache(root); err != nil {
		t.Fatalf("save cache: %v", err)
	}
	project := GetReverseReferenceIndexForProject(root)
	t.Cleanup(func() {
		GetGlobalReverseReferenceIndex().Clear()
		project.Clear()
		FlushReverseReferenceIndexPersist()
	})
	project.Clear()
	GetGlobalReverseReferenceIndex().Clear()
	BindReverseReferenceIndexProjectRoot(root)

	project.AddReference("BLI-2", "REQ-2")
	if deps := project.GetDependents("REQ-1"); !slices.Contains(deps, "BLI-1") {
		t.Fatalf("saved dependent BLI-1 was lost after a mutation: %v", deps)
	}
	if deps := project.GetDependents("REQ-2"); !slices.Contains(deps, "BLI-2") {
		t.Fatalf("new dependent BLI-2 missing: %v", deps)
	}
}
