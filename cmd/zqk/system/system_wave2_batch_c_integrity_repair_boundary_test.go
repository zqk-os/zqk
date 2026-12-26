package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemBatchC_KernelIntegrityCommandsAndHealHelpers(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	kiCmd := NewKernelIntegrityCmd()
	if kiCmd == nil || len(kiCmd.Commands()) < 4 {
		t.Fatal("expected kernel-integrity subcommands")
	}

	repCmd := newKernelIntegrityReportCmd()
	repOut := bindWave2SystemCmd(repCmd, root, "json")
	if err := runKernelIntegrityReport(repCmd, nil); err != nil || repOut.Len() == 0 {
		t.Fatalf("runKernelIntegrityReport: err=%v out=%q", err, repOut.String())
	}

	healDry := newKernelIntegrityHealDanglingCmd()
	bindWave2SystemCmd(healDry, root, "json")
	if err := healDry.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := runKernelIntegrityHealDangling(healDry, nil); err != nil {
		t.Fatalf("runKernelIntegrityHealDangling dry: %v", err)
	}

	healApply := newKernelIntegrityHealDanglingCmd()
	bindWave2SystemCmd(healApply, root, "json")
	if err := healApply.Flags().Set("apply", "true"); err != nil {
		t.Fatalf("set apply: %v", err)
	}
	if err := runKernelIntegrityHealDangling(healApply, nil); err != nil {
		t.Fatalf("runKernelIntegrityHealDangling apply: %v", err)
	}

	bfCmd := newKernelIntegrityBackfillWorkEnvelopeCmd()
	bindWave2SystemCmd(bfCmd, root, "json")
	if err := runKernelIntegrityBackfillWorkEnvelope(bfCmd, nil); err != nil {
		t.Fatalf("runKernelIntegrityBackfillWorkEnvelope: %v", err)
	}

	compCmd := newKernelIntegrityComposeCmd()
	compOut := bindWave2SystemCmd(compCmd, root, "json")
	if err := compCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set compose dry-run: %v", err)
	}
	if err := runKernelIntegrityCompose(compCmd, nil); err != nil || !strings.Contains(compOut.String(), "compiled") {
		t.Fatalf("runKernelIntegrityCompose dry: err=%v out=%q", err, compOut.String())
	}
}

func TestWave2SystemBatchC_KernelIntegrityHealDanglingUnitPaths(t *testing.T) {
	sec := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()
	updated := false
	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "ERR-1" {
				return nil, errors.New("read boom")
			}
			return map[string]any{
				objects.FieldKeyID:       id,
				objects.FieldKeyKind:     objects.KindBacklogItem,
				objects.FieldKeyStatus:   "in_progress",
				objects.FieldKeyGoalRefs: []any{"GOAL-GONE", "GOAL-LIVE"},
			}, nil
		},
		existsFn: func(_ context.Context, _ *storage.SecurityContext, id string) (bool, error) {
			return id == "GOAL-LIVE", nil
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error {
			updated = true
			return nil
		},
	}
	hits := []danglingRefHit{
		{ObjectID: "BLI-1", Field: objects.FieldKeyGoalRefs, MissingRef: "GOAL-GONE"},
		{ObjectID: "ERR-1", Field: objects.FieldKeyGoalRefs, MissingRef: "GOAL-GONE"},
	}
	if skipped := countDryRunSkippedCriteriaLineage(ctx, sec, stub, hits); skipped != 0 {
		t.Fatalf("expected 0 skipped lineage, got %d", skipped)
	}
	out := &kernelIntegrityHealResult{}
	applyKernelIntegrityDanglingRefHeals(ctx, sec, stub, hits, out)
	if !updated || out.Applied != 1 || len(out.Errors) == 0 {
		t.Fatalf("applyKernelIntegrityDanglingRefHeals: updated=%v out=%+v", updated, out)
	}
}

func TestWave2SystemBatchC_TruthSentinelOnceAndRuntime(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")
	cmdNoIDs := NewTruthSentinelCmd()
	bindWave2SystemCmd(cmdNoIDs, root, "json")
	if err := cmdNoIDs.Flags().Set(truthSentinelFlagOnce, "true"); err != nil {
		t.Fatalf("set once: %v", err)
	}
	if err := runTruthSentinel(cmdNoIDs, nil); err == nil {
		t.Fatal("expected error when --once called without --id")
	}

	cmdOnce := NewTruthSentinelCmd()
	onceOut := bindWave2SystemCmd(cmdOnce, root, "json")
	if err := cmdOnce.Flags().Set(truthSentinelFlagOnce, "true"); err != nil {
		t.Fatalf("set once: %v", err)
	}
	if err := cmdOnce.Flags().Set(truthSentinelFlagIDs, "BLI-MISSING-1"); err != nil {
		t.Fatalf("set id: %v", err)
	}
	if err := runTruthSentinel(cmdOnce, nil); err != nil || !strings.Contains(onceOut.String(), "BLI-MISSING-1") {
		t.Fatalf("runTruthSentinel once json: err=%v out=%q", err, onceOut.String())
	}

	cmdText := NewTruthSentinelCmd()
	textOut := bindWave2SystemCmd(cmdText, root, "table")
	if err := cmdText.Flags().Set(truthSentinelFlagOnce, "true"); err != nil {
		t.Fatalf("set once: %v", err)
	}
	if err := cmdText.Flags().Set(truthSentinelFlagIDs, "BLI-MISSING-2"); err != nil {
		t.Fatalf("set id: %v", err)
	}
	if err := runTruthSentinel(cmdText, nil); err != nil || !strings.Contains(textOut.String(), "BLI-MISSING-2") {
		t.Fatalf("runTruthSentinel once table: err=%v out=%q", err, textOut.String())
	}
}

func TestWave2SystemBatchC_RecoverCASAndRepairCASCorruption(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	logger := logging.GetLoggerFromProfile("system")
	sec := pkgctx.NewSystemSecurityContext()
	opts := &caspkg.CASRecoveryOptions{RemoveFromIndexIfMissing: true, RecreateFromIDBased: true, Logger: logger}

	if err := recoverSpecificObjects(context.Background(), sec, &systemWave2FuncStorage{}, []string{"G-1"}, opts, logger); err == nil {
		t.Fatal("expected non-FileObjectStorage error")
	}

	rcEmpty := NewRecoverCASCmd()
	bindWave2SystemCmd(rcEmpty, root, "table")
	if err := rcEmpty.RunE(rcEmpty, nil); err == nil {
		t.Fatal("expected error when neither object IDs nor --kind given")
	}

	rcIDs := NewRecoverCASCmd()
	bindWave2SystemCmd(rcIDs, root, "table")
	if err := rcIDs.RunE(rcIDs, []string{"G-NONEXISTENT"}); err != nil {
		t.Fatalf("recover-cas specific IDs: %v", err)
	}

	rcKind := NewRecoverCASCmd()
	bindWave2SystemCmd(rcKind, root, "table")
	if err := rcKind.Flags().Set("kind", objects.KindGoal); err != nil {
		t.Fatalf("set kind: %v", err)
	}
	if err := rcKind.RunE(rcKind, nil); err != nil {
		t.Fatalf("recover-cas --kind: %v", err)
	}

	tsvPath := filepath.Join(root, "corrupt.tsv")
	if err := fileutil.WriteFile(tsvPath, []byte("object_kind\tobject_id\tfile_path\tmessage\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write tsv: %v", err)
	}
	repCmd := NewRepairCASCorruptionCmd()
	bindWave2SystemCmd(repCmd, root, "table")
	if err := repCmd.Flags().Set("input-file", tsvPath); err != nil {
		t.Fatalf("set input-file: %v", err)
	}
	if err := repCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := repCmd.RunE(repCmd, nil); err != nil {
		t.Fatalf("repair-cas-corruption dry-run: %v", err)
	}
	if c := execCmd(root, "echo", "ok"); c == nil || c.Dir != root {
		t.Fatalf("execCmd unexpected: %+v", c)
	}
}

func TestWave2SystemBatchC_FixHashMismatchesAndRegistryHelpers(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	idFile := filepath.Join(root, "ids.txt")
	if err := fileutil.WriteFile(idFile, []byte("# comment\nGOAL-1\nGOAL-1\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write ids.txt: %v", err)
	}
	fhmCmd := NewFixHashMismatchesCmd()
	fhmOut := bindWave2SystemCmd(fhmCmd, root, "table")
	if err := runFixHashMismatches(fhmCmd, nil, "remove-stale-index", idFile, objects.KindGoal, true); err != nil {
		t.Fatalf("runFixHashMismatches dry-run: %v", err)
	}
	if err := runFixHashMismatches(fhmCmd, []string{"GOAL-1"}, "recompute-hash", "", objects.KindGoal, false); err != nil {
		t.Fatalf("runFixHashMismatches live with kind: %v", err)
	}
	if !strings.Contains(fhmOut.String(), "Hash Mismatch Fix Results") {
		t.Fatalf("expected summary output, got %q", fhmOut.String())
	}
	if err := runFixHashMismatches(fhmCmd, []string{"GOAL-1"}, "force-reindex", "", "", false); err != nil {
		t.Fatalf("runFixHashMismatches live inferred kind: %v", err)
	}
	if err := runFixHashMismatches(fhmCmd, []string{"GOAL-1"}, "bad-strategy", "", "", false); err == nil {
		t.Fatal("expected unknown strategy error")
	}

	logger := logging.GetLoggerFromProfile("system")
	strat, err := createStrategy("remove-stale-index", logger)
	if err != nil {
		t.Fatalf("createStrategy: %v", err)
	}
	reportHashMismatchFixResults(fhmCmd, strat, []string{"A", "B", "C"}, []storage.HashMismatchFixResult{
		{ObjectID: "A", Kind: "goal", Fixed: true, Strategy: strat.Name(), Duration: time.Millisecond},
		{ObjectID: "B", Kind: "goal", Fixed: false},
		{ObjectID: "C", Kind: "goal", Error: errors.New("boom")},
	}, logger)

	kindDir := getKindDirectory(root, objects.KindGoal)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	nonCAS := filepath.Join(kindDir, "GOAL-1.yaml")
	if err := fileutil.WriteFile(nonCAS, []byte("id: GOAL-1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write nonCAS: %v", err)
	}
	badCAS := filepath.Join(kindDir, strings.Repeat("a", 64)+".yaml")
	if err := fileutil.WriteFile(badCAS, []byte("id: GOAL-CAS1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write badCAS: %v", err)
	}
	noIDCAS := filepath.Join(kindDir, strings.Repeat("b", 64)+".yaml")
	if err := fileutil.WriteFile(noIDCAS, []byte("kind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write noIDCAS: %v", err)
	}
	cache := NewObjectIDCache()
	if err := cache.SaveCache(root); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}
	if loaded, err := cache.LoadCache(root); err != nil {
		t.Fatalf("LoadCache (loaded=%v): %v", loaded, err)
	}
	cache.Set("GOAL-1", &ObjectIDCacheEntry{ID: "GOAL-1", Kind: objects.KindGoal, FilePath: nonCAS, MTime: time.Now().Add(-time.Hour), Exists: true})
	uCtx := initializeHashRegistryUpdateContext(cache, root, []string{objects.KindGoal})
	collectModifiedFiles(uCtx)
	if len(uCtx.KindToFiles[objects.KindGoal]) == 0 {
		t.Fatal("expected modified file to be collected")
	}
	if n := updateHashRegistryForKind(uCtx, "unknown_kind_xyz", []string{nonCAS}); n != 0 {
		t.Fatalf("expected 0 for unknown kind, got %d", n)
	}
	if n := updateHashRegistryForKind(uCtx, objects.KindGoal, []string{nonCAS, badCAS, noIDCAS, filepath.Join(kindDir, strings.Repeat("c", 64)+".yaml")}); n < 1 {
		t.Fatalf("expected >=1 updated hash registry entries, got %d", n)
	}
}

func TestWave2SystemBatchC_CascadeAndNotifyAgents(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	CascadeOnObjectChange(context.Background(), "", storage.OpUpdate, objects.KindGoal, "G-1", "")
	CascadeOnObjectChange(context.Background(), root, storage.OpUpdate, objects.KindAuditEvent, "AUD-1", "SES-1")
	CascadeOnObjectChange(context.Background(), root, storage.OpDelete, objects.KindAuditEvent, "AUD-1", "SES-1")
	refreshObjectIDCachePathAfterUpdate(root, objects.KindAuditEvent, "AUD-1")
	refreshObjectIDCachePathAfterUpdate(root, objects.KindGoal, "G-MISS")
	if ctx := withDefaultCacheMode(context.TODO()); ctx == nil {
		t.Fatal("expected non-nil default cache mode context")
	}
	notifyAgentsOfKernelChange(root, storage.OpUpdate, objects.KindGoal, "G-WAKE-1", "SES-1")
	chatPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, paths.IDEHooksLogsSubdir, paths.AgentChatChannelEventsFile)
	if !fileutil.Exists(chatPath) {
		t.Fatalf("expected agent chat channel file at %s", chatPath)
	}
}
