package storage

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedReadyReverseRefCache3456(t *testing.T, root string) string {
	t.Helper()
	baseline := NewReverseReferenceIndexForProject(root)
	baseline.AddReference("BLI-3456-LIVE", "REQ-3456-LIVE")
	if err := baseline.SaveCache(root); err != nil {
		t.Fatalf("baseline SaveCache: %v", err)
	}
	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(root)
	BindReverseReferenceIndexProjectRoot(root)
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(root)
		GetGlobalReverseReferenceIndex().Clear()
		EvictReverseReferenceIndexForProject(root)
	})
	if !GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("expected global reverse reference index to load as ready")
	}
	return filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
}

func readPersistedReverseRefIndex3456(t *testing.T, revPath string) map[string][]string {
	t.Helper()
	data, err := fileutil.ReadFile(revPath)
	if err != nil {
		t.Fatalf("read reverse-reference-index.json: %v", err)
	}
	var payload struct {
		Index map[string][]string `json:"index"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("unmarshal reverse-reference-index.json: %v", err)
	}
	return payload.Index
}

func TestReverseReferenceIndex_ExcludesEphemeralMetricAndStreamObjects_Issue3456(t *testing.T) {
	root := t.TempDir()
	revPath := seedReadyReverseRefCache3456(t, root)

	ephemeralObjects := []struct {
		id  string
		obj map[string]any
	}{
		{id: "SHM-1798244428", obj: map[string]any{objects.FieldKeyID: "SHM-1798244428", objects.FieldKeyKind: objects.KindSchedulerHealthMetric, objects.FieldKeyCreatedBy: "account:system"}},
		{id: "BAS-1798244428000", obj: map[string]any{objects.FieldKeyID: "BAS-1798244428000", objects.FieldKeyKind: objects.KindBaseMetric, objects.FieldKeyCreatedBy: "account:system"}},
		{id: "SHM-1798244429", obj: map[string]any{objects.FieldKeyID: "SHM-1798244429", objects.FieldKeyCreatedBy: "account:system"}},
		{id: "BAS-1798244429000", obj: map[string]any{objects.FieldKeyID: "BAS-1798244429000", objects.FieldKeyCreatedBy: "account:system"}},
		{id: "CMD-1798244428", obj: map[string]any{objects.FieldKeyID: "CMD-1798244428", objects.FieldKeyKind: objects.KindCommandMetric, objects.FieldKeyCreatedBy: "account:system"}},
	}
	for _, tc := range ephemeralObjects {
		updateReverseReferenceIndexOnCreateForProject(root, tc.id, tc.obj)
		updateReverseReferenceIndexOnUpdateForProject(root, tc.id, nil, tc.obj)
		updateReverseReferenceIndexOnIDChangeForProject(root, tc.id+"-OLD", tc.id, tc.obj)
	}
	updateReverseReferenceIndexOnCreateForProject(root, "BLI-3456-REAL", map[string]any{
		objects.FieldKeyID:              "BLI-3456-REAL",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyRequirementRefs: []string{"REQ-3456-LIVE"},
		objects.FieldKeyCreatedBy:       "account:system",
	})
	FlushReverseReferenceIndexPersist()

	idxMap := readPersistedReverseRefIndex3456(t, revPath)
	for refID, deps := range idxMap {
		if strings.HasPrefix(refID, "SHM-") || strings.HasPrefix(refID, "BAS-") || strings.HasPrefix(refID, "CMD-") {
			t.Fatalf("ephemeral object leaked as index key: %s -> %v", refID, deps)
		}
		for _, dep := range deps {
			if strings.HasPrefix(dep, "SHM-") || strings.HasPrefix(dep, "BAS-") || strings.HasPrefix(dep, "CMD-") {
				t.Fatalf("ephemeral object %s leaked under %s: %v", dep, refID, deps)
			}
		}
	}
	deps := idxMap["REQ-3456-LIVE"]
	if !slices.Contains(deps, "BLI-3456-LIVE") || !slices.Contains(deps, "BLI-3456-REAL") {
		t.Fatalf("expected live BLIs under REQ-3456-LIVE, got %v", deps)
	}
}

func TestReverseReferenceIndex_BuildFromScanDropsEphemeralMetrics_Issue3456(t *testing.T) {
	root := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(root)
	writeYAML := func(dir, name, body string) {
		t.Helper()
		fullDir := filepath.Join(processDir, dir)
		if err := fileutil.MkdirAll(fullDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll %s: %v", fullDir, err)
		}
		if err := fileutil.WriteFile(filepath.Join(fullDir, name), []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}
	writeYAML("visions", "VIS-3456-LIVE.yaml", "id: VIS-3456-LIVE\nkind: vision\n")
	writeYAML("goals", "GOAL-3456-LIVE.yaml", "id: GOAL-3456-LIVE\nkind: goal\nvision_ref: VIS-3456-LIVE\n")
	writeYAML("metrics", "SHM-1798244430.yaml", "id: SHM-1798244430\nkind: scheduler_health_metric\ncreated_by: VIS-3456-LIVE\n")
	writeYAML("base_metrics", "BAS-1798244430.yaml", "id: BAS-1798244430\nkind: base_metric\ncreated_by: VIS-3456-LIVE\n")

	revIndex := NewReverseReferenceIndexForProject(root)
	kinds := []string{objects.KindVision, objects.KindGoal, objects.KindSchedulerHealthMetric, objects.KindBaseMetric}
	if err := revIndex.BuildFromScan(root, processDir, kinds); err != nil {
		t.Fatalf("BuildFromScan: %v", err)
	}
	if err := revIndex.SaveCache(root); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}
	idxMap := readPersistedReverseRefIndex3456(t, revIndex.GetCacheFilePath(root))
	deps := idxMap["VIS-3456-LIVE"]
	if !slices.Equal(deps, []string{"GOAL-3456-LIVE"}) {
		t.Fatalf("expected only [GOAL-3456-LIVE] under VIS-3456-LIVE, got %v", deps)
	}
}
