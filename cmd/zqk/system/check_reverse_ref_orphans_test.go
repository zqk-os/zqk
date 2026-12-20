package system

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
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

func TestRefreshCache_RebuildsReverseReferenceIndexAndClearsOrphans(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	projectRoot, err := setupSystemTestEnvironmentRoot(t, proj.Root)
	if err != nil {
		t.Fatalf("setupSystemTestEnvironmentRoot: %v", err)
	}

	t.Cleanup(func() {
		storagepkg.StopReverseReferenceIndexPersistForTest(projectRoot)
		storagepkg.GetGlobalReverseReferenceIndex().Clear()
	})

	// Write one live goal CAS object referencing VIS-001.
	goalDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), objects.GetDirectoryFromKind(objects.KindGoal))
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll goalDir: %v", err)
	}
	livePayload := []byte("id: GOAL-LIVE-001\nkind: goal\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\ntitle: Live Goal\nvision_ref: VIS-001\n")
	liveHash := filecas.CalculateSHA256Hash(livePayload)
	if err := fileutil.WriteFile(filepath.Join(goalDir, liveHash+".yaml"), livePayload, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile live goal CAS blob: %v", err)
	}

	// Seed a valid-format but stale reverse-reference-index.json containing an orphan ID.
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll cacheDir: %v", err)
	}
	staleRevIndex := map[string]any{
		"metadata": map[string]any{
			"version":      "1.0",
			"build_time":   time.Now().UTC().Format(time.RFC3339),
			"project_root": projectRoot,
			"entry_count":  1,
		},
		"index": map[string][]string{
			"VIS-001": {"GOAL-LIVE-001", "GOAL-STALE-ORPHAN"},
		},
	}
	raw, err := json.Marshal(staleRevIndex)
	if err != nil {
		t.Fatalf("Marshal staleRevIndex: %v", err)
	}
	revPath := filepath.Join(cacheDir, reverseRefIndexFilename)
	if err := fileutil.WriteFile(revPath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile stale reverse-reference-index.json: %v", err)
	}

	// Bind the project root so we also exercise the bound-root path (regression guard
	// against BuildFromScan reloading the stale cache mid-scan).
	storagepkg.GetGlobalReverseReferenceIndex().Clear()
	storagepkg.BindReverseReferenceIndexProjectRoot(projectRoot)

	results := []CheckResult{
		{ObjectID: "GOAL-LIVE-001", ObjectKind: objects.KindGoal},
	}
	before := inventoryReverseRefOrphans(projectRoot, results)
	if before.OrphanCount != 1 || before.OrphanIDs[0] != "GOAL-STALE-ORPHAN" {
		t.Fatalf("expected GOAL-STALE-ORPHAN before --refresh-cache, got %+v", before)
	}

	// Invoke the exact --refresh-cache rebuild path used by `zqk system check --refresh-cache`.
	cmd := NewCheckCmd()
	goCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	t.Cleanup(cancel)
	cmd.SetContext(goCtx)
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, projectRoot)
	cliCtx, err := cli.GetContextFromCommand(cmd, initCtx)
	if err != nil {
		t.Fatalf("GetContextFromCommand: %v", err)
	}
	cli.SetContext(cmd, cliCtx)
	if err := cmd.Flags().Set("refresh-cache", "true"); err != nil {
		t.Fatalf("set --refresh-cache: %v", err)
	}

	if got := buildObjectIDCacheIfNeeded(cmd, cliCtx, projectRoot, true, false, "", nil, goCtx); got == nil {
		t.Fatal("buildObjectIDCacheIfNeeded returned nil for --refresh-cache")
	}

	after := inventoryReverseRefOrphans(projectRoot, results)
	if after.OrphanCount != 0 {
		t.Fatalf("expected 0 reverse-ref orphans after --refresh-cache, got %d (%v)", after.OrphanCount, after.OrphanIDs)
	}

	rebuiltBytes, err := fileutil.ReadFile(revPath)
	if err != nil {
		t.Fatalf("ReadFile rebuilt reverse-reference-index.json: %v", err)
	}
	var rebuilt struct {
		Index map[string][]string `json:"index"`
	}
	if err := json.Unmarshal(rebuiltBytes, &rebuilt); err != nil {
		t.Fatalf("Unmarshal rebuilt reverse-reference-index.json: %v", err)
	}
	// VIS-001 has no live object in this fixture, so the rebuild drops the
	// reverse-reference entry that points at the missing object.
	if deps, ok := rebuilt.Index["VIS-001"]; ok {
		t.Fatalf("expected rebuild to drop reverse-reference key VIS-001 for a missing object, got dependents %v", deps)
	}
	for referencedID, deps := range rebuilt.Index {
		for _, dep := range deps {
			if dep == "GOAL-STALE-ORPHAN" {
				t.Fatalf("expected rebuild to drop stale dependent GOAL-STALE-ORPHAN from %s, got %v", referencedID, deps)
			}
		}
	}
}
