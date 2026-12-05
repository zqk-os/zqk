package system

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInventoryReverseRefOrphans_FlagsMissingCASObject(t *testing.T) {
	projectRoot := t.TempDir()
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll cacheDir: %v", err)
	}

	// Create one live CAS object on disk and leave GOAL-SILENTLY-LOST missing.
	goalDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), "goal")
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll goalDir: %v", err)
	}
	livePayload := []byte("id: GOAL-LIVE-001\nkind: goal\ntitle: Live Goal\n")
	liveHash := filecas.CalculateSHA256Hash(livePayload)
	if err := fileutil.WriteFile(filepath.Join(goalDir, liveHash+".yaml"), livePayload, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile live CAS blob: %v", err)
	}

	revIndex := map[string]any{
		"index": map[string][]string{
			"VIS-001": {"GOAL-LIVE-001", "GOAL-SILENTLY-LOST", "GOAL-IN-RESULTS"},
		},
	}
	raw, err := json.Marshal(revIndex)
	if err != nil {
		t.Fatalf("Marshal revIndex: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cacheDir, reverseRefIndexFilename), raw, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile reverse-reference-index.json: %v", err)
	}

	results := []CheckResult{
		{ObjectID: "GOAL-IN-RESULTS", ObjectKind: "goal"},
	}

	inv := inventoryReverseRefOrphans(projectRoot, results)
	if inv.OrphanCount != 1 {
		t.Fatalf("expected 1 orphan ID, got %d (%v)", inv.OrphanCount, inv.OrphanIDs)
	}
	if inv.OrphanIDs[0] != "GOAL-SILENTLY-LOST" {
		t.Fatalf("expected GOAL-SILENTLY-LOST, got %v", inv.OrphanIDs)
	}

	augmented := appendReverseRefOrphanCheckResults(results, inv)
	if len(augmented) != 2 {
		t.Fatalf("expected 2 results after append, got %d", len(augmented))
	}
	orphanRes := augmented[1]
	if orphanRes.ObjectID != "GOAL-SILENTLY-LOST" {
		t.Fatalf("unexpected orphan result object ID: %s", orphanRes.ObjectID)
	}
	if len(orphanRes.Issues) != 1 || orphanRes.Issues[0].Tier != 1 || orphanRes.Issues[0].Category != "cache_integrity" {
		t.Fatalf("expected Tier-1 cache_integrity issue, got %+v", orphanRes.Issues)
	}
	if !strings.Contains(orphanRes.Issues[0].Message, "GOAL-SILENTLY-LOST") {
		t.Fatalf("expected message to mention GOAL-SILENTLY-LOST, got %q", orphanRes.Issues[0].Message)
	}

	var buf strings.Builder
	writeReverseRefOrphanSummary(&buf, inv)
	if !strings.Contains(buf.String(), "GOAL-SILENTLY-LOST") {
		t.Fatalf("expected summary to mention GOAL-SILENTLY-LOST, got %q", buf.String())
	}
}

func TestInventoryReverseRefOrphans_CleanWhenAllLive(t *testing.T) {
	projectRoot := t.TempDir()
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll cacheDir: %v", err)
	}
	revIndex := map[string]any{
		"index": map[string][]string{
			"VIS-001": {"GOAL-001"},
		},
	}
	raw, err := json.Marshal(revIndex)
	if err != nil {
		t.Fatalf("Marshal revIndex: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cacheDir, reverseRefIndexFilename), raw, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile reverse-reference-index.json: %v", err)
	}

	results := []CheckResult{
		{ObjectID: "GOAL-001", ObjectKind: "goal"},
	}
	inv := inventoryReverseRefOrphans(projectRoot, results)
	if inv.OrphanCount != 0 {
		t.Fatalf("expected 0 orphans when all referenced dependents are live, got %d (%v)", inv.OrphanCount, inv.OrphanIDs)
	}
}
