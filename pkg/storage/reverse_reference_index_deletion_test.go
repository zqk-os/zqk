package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func reverseIndexHasKey(index *ReverseReferenceIndex, key string) bool {
	index.mu.RLock()
	defer index.mu.RUnlock()
	_, ok := index.index[key]
	return ok
}

func TestReverseReferenceIndex_RemoveObjectDropsDeletedObjectKey(t *testing.T) {
	index := NewReverseReferenceIndexForProject(t.TempDir())

	deleted := "CRIT-DELETED-001"
	requirement := "REQ-LIVE-001"
	backlog := "BLI-LIVE-001"
	account := "ACC-SYSTEM"

	// The deleted criterion references the requirement and the account.
	index.AddReference(deleted, requirement)
	index.AddReference(deleted, account)
	// Live objects reference the criterion.
	index.AddReference(requirement, deleted)
	index.AddReference(backlog, deleted)
	// Legitimate relationship between live objects.
	index.AddReference(backlog, requirement)

	index.RemoveObject(deleted)

	if reverseIndexHasKey(index, deleted) {
		t.Fatalf("deleted object %s remains as a reverse-reference key with dependents %v", deleted, index.GetDependents(deleted))
	}
	if containsID(index.GetDependents(requirement), deleted) {
		t.Fatalf("deleted object %s remains a dependent of %s: %v", deleted, requirement, index.GetDependents(requirement))
	}
	if containsID(index.GetDependents(account), deleted) {
		t.Fatalf("deleted object %s remains a dependent of %s: %v", deleted, account, index.GetDependents(account))
	}
	if containsID(index.GetReferencedObjectIDs(requirement), deleted) {
		t.Fatalf("forward index of %s still references deleted object %s: %v", requirement, deleted, index.GetReferencedObjectIDs(requirement))
	}
	if !containsID(index.GetDependents(requirement), backlog) {
		t.Fatalf("legitimate dependent %s of %s was removed: %v", backlog, requirement, index.GetDependents(requirement))
	}
}

func TestReverseReferenceIndex_DeleteBeforeCacheLoadDoesNotRestoreDeletedObject(t *testing.T) {
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() {
		resetReverseReferenceIndexSyncForTest(t)
	})

	tmpDir := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(tmpDir)
		EvictReverseReferenceIndexForProject(tmpDir)
	})

	deleted := "CRIT-DELETED-RELOAD"
	requirement := "REQ-LIVE-RELOAD"

	seed := NewReverseReferenceIndexForProject(tmpDir)
	seed.AddReference(deleted, requirement)
	seed.AddReference(deleted, "ACC-SYSTEM")
	seed.AddReference(requirement, deleted)
	seed.AddReference("BLI-LIVE-RELOAD", requirement)
	if err := seed.SaveCache(tmpDir); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	// Simulate a process that deletes before the reverse-reference cache is loaded.
	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(tmpDir)
	revRefBoundRoot.Store(tmpDir)
	GetGlobalReverseReferenceIndex().setProjectRoot(tmpDir)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("expected global reverse-reference index to be unloaded")
	}

	updateReverseReferenceIndexOnDeleteForProject(tmpDir, deleted)
	FlushReverseReferenceIndexPersist()

	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	data, err := fileutil.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	var cacheData struct {
		Index map[string][]string `json:"index"`
	}
	if err := json.Unmarshal(data, &cacheData); err != nil {
		t.Fatalf("unmarshal cache: %v", err)
	}
	if _, ok := cacheData.Index[deleted]; ok {
		t.Fatalf("persisted cache still has deleted object key %s: %v", deleted, cacheData.Index[deleted])
	}
	for referencedID, deps := range cacheData.Index {
		if containsID(deps, deleted) {
			t.Fatalf("persisted cache still lists deleted object %s as dependent of %s: %v", deleted, referencedID, deps)
		}
	}
	if !containsID(cacheData.Index[requirement], "BLI-LIVE-RELOAD") {
		t.Fatalf("persisted cache lost legitimate dependent of %s: %v", requirement, cacheData.Index[requirement])
	}
}

func writeReverseRefScanObject(t *testing.T, dir, id, kind string, fields map[string]any) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	obj := map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          kind,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	for k, v := range fields {
		obj[k] = v
	}
	data, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal %s: %v", id, err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, id+".yaml"), data, paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", id, err)
	}
}

func TestReverseReferenceIndex_BuildFromScanDropsReferencesToDeletedObjects(t *testing.T) {
	tmpDir := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(tmpDir)
	reqDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindRequirement))
	bliDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	critDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindCriteria))

	deleted := "CRIT-DELETED-SCAN"
	liveCrit := "CRIT-LIVE-SCAN"
	requirement := "REQ-LIVE-SCAN"
	backlog := "BLI-LIVE-SCAN"

	writeReverseRefScanObject(t, critDir, liveCrit, objects.KindCriteria, map[string]any{
		"requirement_refs": []any{requirement},
	})
	writeReverseRefScanObject(t, reqDir, requirement, objects.KindRequirement, map[string]any{
		"criteria_refs": []any{deleted, liveCrit},
	})
	writeReverseRefScanObject(t, bliDir, backlog, objects.KindBacklogItem, map[string]any{
		"criteria_refs":    []any{deleted, liveCrit},
		"requirement_refs": []any{requirement},
	})

	index := NewReverseReferenceIndexForProject(tmpDir)
	// Stale entries from before deletion, including the deleted object as a dependent.
	index.AddReference(deleted, requirement)
	index.AddReference(deleted, "ACC-SYSTEM")
	index.AddReference(requirement, deleted)

	kinds := []string{objects.KindRequirement, objects.KindBacklogItem, objects.KindCriteria}
	if err := index.BuildFromScan(tmpDir, processDir, kinds); err != nil {
		t.Fatalf("BuildFromScan: %v", err)
	}

	if reverseIndexHasKey(index, deleted) {
		t.Fatalf("rebuild kept deleted object %s as key: %v", deleted, index.GetDependents(deleted))
	}
	index.mu.RLock()
	for referencedID, deps := range index.index {
		if containsID(deps, deleted) {
			index.mu.RUnlock()
			t.Fatalf("rebuild kept deleted object %s as dependent of %s: %v", deleted, referencedID, deps)
		}
	}
	index.mu.RUnlock()

	if !containsID(index.GetDependents(liveCrit), requirement) || !containsID(index.GetDependents(liveCrit), backlog) {
		t.Fatalf("rebuild lost legitimate dependents of live criterion %s: %v", liveCrit, index.GetDependents(liveCrit))
	}
	if !containsID(index.GetDependents(requirement), liveCrit) {
		t.Fatalf("rebuild lost legitimate dependent %s of %s: %v", liveCrit, requirement, index.GetDependents(requirement))
	}
	if !containsID(index.GetDependents(requirement), backlog) {
		t.Fatalf("rebuild lost legitimate dependent %s of %s: %v", backlog, requirement, index.GetDependents(requirement))
	}
}
