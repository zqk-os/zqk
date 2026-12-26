package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type seededBLI3452 struct {
	id     string
	status string
	path   string
	raw    []byte
}

func seedBacklogItemsAndWAL3452(t *testing.T, projectRoot string, statuses []string) ([]seededBLI3452, []CheckResult) {
	t.Helper()
	bliDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), objects.GetDirectoryFromKind(objects.KindBacklogItem))
	if err := fileutil.MkdirAll(bliDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll backlog_item dir: %v", err)
	}
	cas := storagepkg.NewContentAddressableStorage(bliDir, objects.KindBacklogItem)
	wal, err := lifecycle.NewLifecycleEventWAL(projectRoot)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	t.Cleanup(func() { _ = wal.Close() })

	seeded := make([]seededBLI3452, 0, len(statuses))
	results := make([]CheckResult, 0, len(statuses))
	for _, st := range statuses {
		id := "BLI-3452-" + st
		raw := []byte("id: " + id + "\nkind: backlog_item\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\ntitle: " + id + "\nstatus: " + st + "\n")
		hash := filecas.CalculateSHA256Hash(raw)
		fp := filepath.Join(bliDir, hash+".yaml")
		if err := fileutil.WriteFile(fp, raw, paths.FilePerm644); err != nil {
			t.Fatalf("write CAS blob %s: %v", id, err)
		}
		if err := cas.GetIndex().SetMapping(id, hash); err != nil {
			t.Fatalf("SetMapping %s: %v", id, err)
		}
		if err := wal.Append(&lifecycle.LifecycleEvent{
			EventType:  lifecycle.EventTypeStatusTransition,
			Kind:       objects.KindBacklogItem,
			ID:         id,
			FromStatus: objects.ObjectStatusConceptual,
			ToStatus:   st,
			Ts:         time.Now().UTC(),
		}); err != nil {
			t.Fatalf("append WAL %s: %v", id, err)
		}
		seeded = append(seeded, seededBLI3452{id: id, status: st, path: fp, raw: raw})
		results = append(results, CheckResult{ObjectID: id, ObjectKind: objects.KindBacklogItem, FilePath: fp, Status: st})
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("save CAS index: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("sync WAL: %v", err)
	}
	return seeded, results
}

func TestAutoFixCacheIntegrity_PreservesBacklogLifecycleAndWAL_Issue3452(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	projectRoot, err := setupSystemTestEnvironmentRoot(t, proj.Root)
	if err != nil {
		t.Fatalf("setupSystemTestEnvironmentRoot: %v", err)
	}
	t.Cleanup(func() {
		lifecycle.InvalidateWALStatusCache(projectRoot)
		storagepkg.StopReverseReferenceIndexPersistForTest(projectRoot)
		storagepkg.GetGlobalReverseReferenceIndex().Clear()
	})

	statuses := []string{"testing", objects.ObjectStatusOriginated, objects.ObjectStatusInProgress, objects.ObjectStatusPlanned}
	seeded, results := seedBacklogItemsAndWAL3452(t, projectRoot, statuses)
	revPath := writeStaleRevIndex3452(t, projectRoot, "GOAL-DANGLING-3452")
	storagepkg.GetGlobalReverseReferenceIndex().Clear()
	storagepkg.BindReverseReferenceIndexProjectRoot(projectRoot)

	cmd := NewCheckCmd()
	goCtx := pkgctx.NewSystemContext()
	cmd.SetContext(goCtx)
	if err := cmd.Flags().Set("tier", "1"); err != nil {
		t.Fatalf("set --tier: %v", err)
	}
	if err := cmd.Flags().Set("auto-fix", "true"); err != nil {
		t.Fatalf("set --auto-fix: %v", err)
	}

	out, _, revInv, invErr := appendOutputCASAndReverseRefInventoriesWithContext(goCtx, cmd, projectRoot, results)
	if invErr != nil {
		t.Fatalf("appendOutputCASAndReverseRefInventoriesWithContext: %v", invErr)
	}
	if revInv.OrphanCount != 0 {
		t.Fatalf("expected 0 reverse-ref orphans after tier-1 --auto-fix, got %+v", revInv)
	}
	assertNoDanglingAndNoBLIRegressions3452(t, projectRoot, revPath, seeded, out)
}

func writeStaleRevIndex3452(t *testing.T, projectRoot, danglingID string) string {
	t.Helper()
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll cacheDir: %v", err)
	}
	raw, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"version":      "1.0",
			"build_time":   time.Now().UTC().Format(time.RFC3339),
			"project_root": projectRoot,
			"entry_count":  1,
		},
		"index": map[string][]string{
			"VIS-3452": {danglingID},
		},
	})
	if err != nil {
		t.Fatalf("marshal stale rev index: %v", err)
	}
	revPath := filepath.Join(cacheDir, reverseRefIndexFilename)
	if err := fileutil.WriteFile(revPath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("write stale rev index: %v", err)
	}
	return revPath
}

func assertNoDanglingAndNoBLIRegressions3452(t *testing.T, projectRoot, revPath string, seeded []seededBLI3452, results []CheckResult) {
	t.Helper()
	rebuiltBytes, err := fileutil.ReadFile(revPath)
	if err != nil {
		t.Fatalf("read rebuilt reverse-reference-index.json: %v", err)
	}
	if bytes.Contains(rebuiltBytes, []byte("GOAL-DANGLING-3452")) {
		t.Fatalf("dangling ID GOAL-DANGLING-3452 remained in reverse-reference-index.json: %s", string(rebuiltBytes))
	}
	for _, r := range results {
		for _, iss := range r.Issues {
			if iss.Category == "cache_integrity" {
				t.Fatalf("unexpected cache_integrity issue after --auto-fix on %s: %+v", r.ObjectID, iss)
			}
		}
	}

	bliDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), objects.GetDirectoryFromKind(objects.KindBacklogItem))
	lifecycle.InvalidateWALStatusCache(projectRoot)
	for _, s := range seeded {
		afterRaw, readErr := fileutil.ReadFile(s.path)
		if readErr != nil || !bytes.Equal(afterRaw, s.raw) {
			t.Fatalf("CAS file modified for %s: err=%v raw=%q", s.id, readErr, string(afterRaw))
		}
		walState, found, walErr := lifecycle.LookupLatestWALState(projectRoot, objects.KindBacklogItem, s.id)
		if walErr != nil || !found || walState.Status != s.status {
			t.Fatalf("WAL state regressed for %s: found=%v err=%v got=%q want=%q", s.id, found, walErr, walState.Status, s.status)
		}
		parsed := &parser.ParsedObject{ID: s.id, Kind: objects.KindBacklogItem, Status: s.status}
		if issues := checkLifecycleWALConsistency(projectRoot, parsed, objects.KindBacklogItem, s.id, bliDir, s.path, afterRaw, nil); len(issues) != 0 {
			t.Fatalf("expected 0 WAL mismatches for %s, got %+v", s.id, issues)
		}
	}

	followUpCmd := NewCheckCmd()
	followUpCmd.SetContext(context.Background())
	_, _, followInv, followErr := appendOutputCASAndReverseRefInventoriesWithContext(context.Background(), followUpCmd, projectRoot, results)
	if followErr != nil || followInv.OrphanCount != 0 {
		t.Fatalf("expected 0 follow-up orphans, got inv=%+v err=%v", followInv, followErr)
	}
}

func TestSpecAutoFixer_NeverRegressesValidLifecycleStatus_Issue3452(t *testing.T) {
	_, testRoot := setupSpecAutoFixerTest(t)
	_ = testRoot

	fieldMap := map[string]any{
		"validation": map[string]any{
			"enum": []any{objects.ObjectStatusExploring, objects.ObjectStatusValidated, objects.ObjectStatusPlanned},
		},
	}
	for _, status := range []string{"testing", objects.ObjectStatusOriginated, objects.ObjectStatusInProgress, objects.ObjectStatusPlanned} {
		if val, msg := resolveEnumValidationFix(objects.KindBacklogItem, objects.FieldKeyStatus, status, fieldMap); val != nil || msg != "" {
			t.Fatalf("resolveEnumValidationFix rewrote status %q to %v (%s)", status, val, msg)
		}
	}

	baseCtx := pkgctx.NewSystemContext()
	noGlassCtx := buildSpecFixUpdateContext(baseCtx, objects.KindBacklogItem,
		map[string]any{objects.FieldKeyStatus: "testing"},
		map[string]any{objects.FieldKeyStatus: objects.ObjectStatusExploring}, false)
	if pkgctx.IsLifecycleBreakGlass(noGlassCtx) {
		t.Fatal("must not grant lifecycle break-glass when regressing a valid backlog_item status")
	}

	invalidGlassCtx := buildSpecFixUpdateContext(baseCtx, objects.KindOrganization,
		map[string]any{objects.FieldKeyStatus: "approved"},
		map[string]any{objects.FieldKeyStatus: objects.ObjectStatusConceptual}, false)
	if !pkgctx.IsLifecycleBreakGlass(invalidGlassCtx) {
		t.Fatal("expected lifecycle break-glass when repairing invalid status on organization")
	}

	demoteGlassCtx := buildSpecFixUpdateContext(baseCtx, objects.KindAgentTask,
		map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete},
		map[string]any{objects.FieldKeyStatus: objects.ObjectStatusError}, true)
	if !pkgctx.IsLifecycleBreakGlass(demoteGlassCtx) {
		t.Fatal("expected lifecycle break-glass when demoting to error")
	}

	cmd := NewCheckCmd()
	if err := cmd.Flags().Set("tier", "1"); err != nil {
		t.Fatalf("set --tier: %v", err)
	}
	filtered := filterIssuesForAutoFixTier(cmd, []Issue{
		{Tier: 1, Category: "integrity", Message: "t1"},
		{Tier: 2, Category: "instance_validation", Message: "t2"},
		{Tier: 3, Category: "instance_validation", Message: "t3"},
		{Tier: 4, Category: "documentation_policy", Message: "t4"},
	})
	if len(filtered) != 1 || filtered[0].Tier != 1 {
		t.Fatalf("expected only tier-1 issue, got %+v", filtered)
	}
}
