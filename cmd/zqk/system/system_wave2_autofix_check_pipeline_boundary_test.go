package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2SystemAutoFixBatch_StaleLiveIssuesAndTracePersistence(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	res := &ProcessBatchResult{}
	stale := []AutoFixBatchIssue{{
		ObjectID: "G-1", ObjectKind: objects.KindGoal,
		Issue: Issue{Tier: 2, Category: "schema", Message: "old issue", AutoFixable: true},
	}}
	if n := recordStaleAutoFixIssues(stale, res); n != 1 || res.Skipped != 1 || len(res.Trace) != 1 {
		t.Fatalf("recordStaleAutoFixIssues: n=%d res=%+v", n, res)
	}

	root := t.TempDir()
	fixCtx := &AutoFixContext{
		Ctx:     cli.ContextForProjectRoot(root),
		Obj:     &parser.ParsedObject{ID: "G-1", Kind: objects.KindGoal, Properties: map[string]any{"title": "T"}},
		Kind:    objects.KindGoal,
		Logger:  logger,
		AutoFix: true,
		Force:   true,
	}
	live := []AutoFixBatchIssue{
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, Issue: Issue{Tier: 4, Category: "documentation_policy", Message: "Doc rule (Recommendation: add summary)", AutoFixable: true}},
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, Issue: Issue{Tier: 2, Category: "unknown_cat", Message: "cannot fix"}},
	}
	fixed, skipped, idxs := applyAutoFixLiveIssues(fixCtx, fixCtx.Obj, live, nil, nil, nil, "B-1", logger, res)
	if fixed != 1 || skipped != 1 || len(idxs) != 1 {
		t.Fatalf("applyAutoFixLiveIssues = (%d, %d, %v)", fixed, skipped, idxs)
	}
	updateAutoFixTracePersistence(res.Trace, append(idxs, -1, 999), true)
	if !res.Trace[idxs[0]].Persisted {
		t.Fatal("expected persisted trace entry")
	}
	updateAutoFixTracePersistence(res.Trace, idxs, false)
	if res.Trace[idxs[0]].Persisted {
		t.Fatal("expected non-persisted trace entry after abort")
	}

	logSkippedIssue(fixCtx, "G-1", 0, live[1].Issue)
	if msg := processDocumentationPolicyIssue(fixCtx, Issue{Message: "no rec"}); msg != "" {
		t.Fatalf("expected empty doc policy fix without recommendation, got %q", msg)
	}
	markAllInternalObjectsAsRecentlyUpdated(fixCtx.Ctx)
	markRecentlyCreatedObjects(fixCtx.Ctx, objects.KindGoal, "G-1")
	reason := demoteReasonFromIssues([]Issue{{Tier: 1, Category: "schema", Message: "Field title is required"}})
	if fieldNameFromRequiredMessage("Field title is required") != "title" || fieldNameFromRequiredMessage("other") != "" {
		t.Fatalf("unexpected fieldNameFromRequiredMessage (demote=%q)", reason)
	}
	if !propertyIsEmptyOrMissing(map[string]any{"a": "  "}, "a") || propertyIsEmptyOrMissing(map[string]any{"a": "ok"}, "a") {
		t.Fatal("unexpected propertyIsEmptyOrMissing")
	}
	if !propertyStillReferences(map[string]any{"refs": []string{"G-1"}}, "refs", "G-1") || propertyStillReferences(map[string]any{}, "refs", "G-1") {
		t.Fatal("unexpected propertyStillReferences")
	}
}

func TestWave2SystemCheckImpl_BlockingCheckAndPristineVerdict(t *testing.T) {
	if res := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: ""}); res.HasBlockingIssues {
		t.Fatal("empty root blocking check should not block")
	}
	root := newSystemWave2TempRoot(t)
	if res := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: root}); res.HasBlockingIssues {
		t.Fatal("empty workspace blocking check should not block")
	}
	hasB, bIssues := collectBlockingTierIssues([]CheckResult{{
		ObjectID: "G-1", ObjectKind: objects.KindGoal,
		Issues: []Issue{{Tier: 1, Category: "schema", Message: "broken"}, {Tier: 2, Category: "warn", Message: "minor"}},
	}}, nil)
	if !hasB || len(bIssues) != 1 {
		t.Fatalf("collectBlockingTierIssues = (%v, %+v)", hasB, bIssues)
	}
	if hasErr, errIssues := collectBlockingTierIssues(nil, context.Canceled); hasErr || len(errIssues) != 0 {
		t.Fatal("error should yield no blocking issues")
	}

	// EvaluateSystemCheckPristine across exit codes 0, 1, 2, 3, 4
	if err := EvaluateSystemCheckPristine(nil, nil, root); err != nil {
		t.Fatalf("healthy pristine expected nil, got %v", err)
	}
	if err := EvaluateSystemCheckPristine([]CheckResult{{ObjectID: "G-1", Issues: []Issue{{Tier: 1, Category: "integrity", Message: "bad hash"}}}}, nil, root); err == nil {
		t.Fatal("expected exit code 2 integrity error")
	}
	if err := EvaluateSystemCheckPristine([]CheckResult{{ObjectID: "G-1", Issues: []Issue{{Tier: 1, Category: "schema", Message: "bad"}}}}, nil, root); err == nil {
		t.Fatal("expected exit code 1 tier1 error")
	}
	afDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(afDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir autofix: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(afDir, "AUTOFIX-1.json"), []byte(`{}`), 0600); err != nil {
		t.Fatalf("write autofix: %v", err)
	}
	if countUnprocessedAutofixBatches(root) != 1 {
		t.Fatal("expected 1 unprocessed batch")
	}
	if err := EvaluateSystemCheckPristine(nil, nil, root); err == nil {
		t.Fatal("expected exit code 4 unprocessed batch error")
	}
	clearUnprocessedAutofixBatchesWhenGreen(root)
	if countUnprocessedAutofixBatches(root) != 0 {
		t.Fatal("expected cleared unprocessed batches")
	}
	warnRes := []CheckResult{{ObjectID: "G-2", Issues: []Issue{{Tier: 2, Category: "schema", Message: "warn"}}}}
	if err := EvaluateSystemCheckPristine(warnRes, nil, root); err == nil {
		t.Fatal("expected exit code 3 warning error")
	}
	if err := EvaluateSystemCheckPristine(warnRes, nil, root, SystemCheckOptions{IgnoreWarnings: true}); err != nil {
		t.Fatalf("IgnoreWarnings expected nil, got %v", err)
	}
	var sb strings.Builder
	writeIOResourceHygieneSummary(&sb, root)
	writeRemedySummary(&sb, &cobra.Command{Use: "check"}, root, warnRes)
	if applyAutoRemedyWALReconciliation(root, warnRes) != 0 {
		t.Fatal("expected 0 WAL reconciliations for non-WAL warning")
	}
}

func TestWave2SystemCheckPipeline_ProactiveCleanupAndNoopSink(t *testing.T) {
	sink := noopMetricsSinkSystemCheck{}
	sink.RecordStage(context.Background(), "k", "s", time.Millisecond, nil)
	sink.RecordStageWithBuckets(context.Background(), "k", "s", time.Millisecond, nil, map[string]string{"a": "b"})

	root := t.TempDir()
	needForce, stampPath := needsProactiveCASCleanup(root, true, false)
	if !needForce || stampPath == "" {
		t.Fatalf("expected force cleanup true, got (%v, %q)", needForce, stampPath)
	}
	if needMissing, spMissing := needsProactiveCASCleanup(root, false, false); !needMissing || spMissing == "" {
		t.Fatal("expected missing stamp cleanup true")
	}
	if err := fileutil.MkdirAll(filepath.Dir(stampPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	if err := fileutil.WriteFile(stampPath, []byte("ok"), 0600); err != nil {
		t.Fatalf("write stamp: %v", err)
	}
	if needFresh, spFresh := needsProactiveCASCleanup(root, false, false); needFresh || spFresh == "" {
		t.Fatal("expected fresh stamp cleanup false")
	}

	// stageIngest error paths & stageSystemCheckCacheLoadBuild invalid payload
	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: map[string]any{}}
	if _, err := (&systemCheckPipelinePayload{}).stageIngest(pctx, nil); err == nil {
		t.Fatal("expected nil cmd error")
	}
	if _, err := (&systemCheckPipelinePayload{cmd: &cobra.Command{Use: "check"}}).stageIngest(pctx, nil); err == nil {
		t.Fatal("expected nil ctx error")
	}
	if _, err := stageSystemCheckCacheLoadBuild(pctx, "wrong"); err == nil {
		t.Fatal("expected wrong payload error")
	}

	cmd := newSystemWave2CmdOnly(t, root, "table", nil)
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("force", true, "")
	cmd.Flags().Bool("clear-cache", false, "")
	if err := cmd.Flags().Set("auto-fix", "true"); err != nil {
		t.Fatalf("set auto-fix: %v", err)
	}
	if err := cmd.Flags().Set("force", "true"); err != nil {
		t.Fatalf("set force: %v", err)
	}
	plLoad := &systemCheckPipelinePayload{
		cmd:       cmd,
		cancelCtx: context.Background(),
		checkCtx: &AsyncCheckContext{
			Cmd:         cmd,
			Ctx:         cli.ContextForProjectRoot(root),
			ProjectRoot: root,
			Logger:      logging.GetLoggerFromProfile(systemProfileSystem),
		},
	}
	if err := runProactiveCASCleanupIfNeeded(plLoad); err != nil {
		t.Fatalf("runProactiveCASCleanupIfNeeded empty workspace: %v", err)
	}
	waitForProactiveCASCleanup(plLoad, []string{objects.KindGoal}, stampPath)
}

func TestWave2SystemCheckIntegrity_CASHashFileAndObjectFallbacks(t *testing.T) {
	root := t.TempDir()
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindGoal))
	subDir := filepath.Join(kindDir, "2026-12")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kind subDir: %v", err)
	}
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)
	p1 := filepath.Join(kindDir, h1+".yaml")
	p2 := filepath.Join(subDir, h2+".yaml")
	if err := fileutil.WriteFile(p1, []byte("id: G-1\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write p1: %v", err)
	}
	if err := fileutil.WriteFile(p2, []byte("id: G-2\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write p2: %v", err)
	}
	if findCASHashFilePath("", h1) != "" || findCASHashFilePath(kindDir, h1) != p1 || findCASHashFilePath(kindDir, h2) != p2 || findCASHashFilePath(kindDir, strings.Repeat("c", 64)) != "" {
		t.Fatal("unexpected findCASHashFilePath results")
	}
	if !casHashFileExists(kindDir, h1) || !casHashFileExists(kindDir, h2) || casHashFileExists("", h1) || casHashFileExists(kindDir, strings.Repeat("d", 64)) {
		t.Fatal("unexpected casHashFileExists results")
	}
	if iss, af := checkIntegrityWithRegistry(cli.ContextForProjectRoot(root), &parser.ParsedObject{ID: "G-MISS"}, filepath.Join(kindDir, "missing.yaml"), objects.KindGoal, nil); len(iss) == 0 || len(af) != 0 {
		t.Fatal("expected read failure issue for missing file")
	}
	if wave5ExtractCASFilenameHash(h1+".yaml") != h1 || wave5ExtractCASFilenameHash("short.yaml") != "" || wave5ExtractCASFilenameHash("notyaml.txt") != "" {
		t.Fatal("unexpected wave5ExtractCASFilenameHash")
	}

	// check_object_helpers fallback & debug logging
	cmd := newSystemWave2CmdOnly(t, root, "table", nil)
	cmd.Flags().Bool("verbose", true, "")
	obj := &parser.ParsedObject{ID: "POL-DEBUG-001", Kind: objects.KindPolicy, Properties: map[string]any{"title": "Dbg"}}
	chkCtx := initializeCheckObjectContext(cli.ContextForProjectRoot(root), nil, cmd, obj, p1, objects.KindAuditEvent, []byte("id: POL-DEBUG-001\nkind: policy\ntitle: FromContent\n"), nil, nil, nil, nil, nil, nil, nil, nil)
	if normalizeKindForCheck(chkCtx) == "" {
		t.Fatal("expected normalized kind")
	}
	if m := getFallbackObjectMap(chkCtx); m["title"] != "Dbg" {
		t.Fatalf("getFallbackObjectMap: %v", m)
	}
	yp := parser.NewYAMLParser()
	if m := getFallbackObjectMapWithContent(chkCtx, yp); m["title"] != "FromContent" {
		t.Fatalf("getFallbackObjectMapWithContent: %v", m)
	}
	chkCtx.Content = []byte(":\tinvalid")
	if m := getFallbackObjectMapWithContent(chkCtx, yp); m["title"] != "Dbg" {
		t.Fatalf("getFallbackObjectMapWithContent fallback: %v", m)
	}
	logDebugParseSuccess(chkCtx, map[string]any{"body": "b", "category": "c"})
	chkCtx.Kind = objects.KindAuditEvent
	logValidationPhaseStart(chkCtx, "integrity")
}

func TestWave2SystemSetupAsyncValidation_HashRegistriesAndContextHelpers(t *testing.T) {
	root := t.TempDir()
	cmd := newSystemWave2CmdOnly(t, root, "table", nil)
	cmd.Flags().Bool("fast", true, "")
	cmd.Flags().Bool("check-refs", false, "")
	if err := cmd.Flags().Set("fast", "true"); err != nil {
		t.Fatalf("set fast: %v", err)
	}
	cliCtx := cli.ContextForProjectRoot(root)
	fast, refs := getAsyncValidationFlags(cmd, cliCtx)
	if !fast || refs {
		t.Fatalf("getAsyncValidationFlags = (%v, %v)", fast, refs)
	}
	metrics := validation.NewValidationMetrics()
	asyncCtx := initializeAsyncValidationContext(cmd, cliCtx, root, metrics)
	if reg := getHashRegistryForValidation(context.Background(), asyncCtx, "unknown_kind_xyz", filepath.Join(root, "x.yaml")); reg != nil {
		t.Fatalf("expected nil registry for unknown kind, got %v", reg)
	}
	kindDir := getKindDirectory(root, objects.KindGoal)
	if err := fileutil.MkdirAll(filepath.Join(kindDir, "2026-12"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	rNon := getHashRegistryForValidation(context.Background(), asyncCtx, objects.KindGoal, filepath.Join(kindDir, "G-1.yaml"))
	rNonCached := getHashRegistryForValidation(context.Background(), asyncCtx, objects.KindGoal, filepath.Join(kindDir, "G-2.yaml"))
	rBucket := getHashRegistryForValidation(context.Background(), asyncCtx, objects.KindGoal, filepath.Join(kindDir, "2026-12", "G-3.yaml"))
	if rNon == nil || rNonCached == nil || rBucket == nil {
		t.Fatalf("expected non-nil registries: non=%v cached=%v bucket=%v", rNon, rNonCached, rBucket)
	}

	// context_helpers
	if got, err := resolveSystemCliContextWithFallback(cmd); err != nil || got == nil {
		t.Fatalf("resolveSystemCliContextWithFallback: %v %v", got, err)
	}
	var mu sync.Mutex
	ran := false
	runLocked(&mu, func() { ran = true })
	if !ran || profileOrDefault("", "fallback") != "fallback" {
		t.Fatal("unexpected runLocked/profileOrDefault")
	}
	shutdownStorageProvider(nil)
	stopAsyncValidatorBestEffort(nil)
	sp, cleanup := initCheckCoordinationStorage("")
	cleanup()
	if sp != nil {
		t.Fatal("expected nil storage for empty root")
	}
	if resolvedCtx, resolvedLog, err := resolveContextAndLogger(&cobra.Command{Use: "x"}, systemProfileHuman); err != nil || resolvedCtx == nil || resolvedLog == nil {
		t.Fatalf("resolveContextAndLogger default: ctx=%v log=%v err=%v", resolvedCtx, resolvedLog, err)
	}
}

func TestWave2SystemValidationCompletion_AndAutoFixSchedulerBatcher(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	v := validation.NewAsyncValidator(context.Background(), root, 1, time.Minute)
	vpc := &ValidationProgressContext{
		Cmd:                newSystemWave2CmdOnly(t, root, "json", nil),
		Ctx:                cli.ContextForProjectRoot(root),
		Validator:          v,
		Metrics:            validation.NewValidationMetrics(),
		Logger:             logger,
		ProjectRoot:        root,
		EnqueuedObjectIDs:  map[string]bool{"G-1": true, "G-2": true},
		CachedCheckResults: map[string]CheckResult{"G-1": {ObjectID: "G-1", ObjectKind: objects.KindGoal}},
	}
	results := collectResultsForCompletion(vpc, map[string]string{"G-2": "parse timeout"})
	if len(results) != 2 {
		t.Fatalf("expected 2 collected results, got %d", len(results))
	}

	// AutoFixSchedulerBatcher
	batcher := NewAutoFixSchedulerBatcher(root, logger)
	issues := batcher.CollectAutoFixableIssues([]CheckResult{{
		ObjectID: "G-1", ObjectKind: objects.KindGoal, FilePath: filepath.Join(root, "G-1.yaml"),
		Issues: []Issue{{Tier: 4, Category: "integrity", Message: "missing hash", AutoFixable: true}},
	}})
	if len(issues) != 1 {
		t.Fatalf("expected 1 auto-fixable issue, got %d", len(issues))
	}
	batches := batcher.CreateBatches(issues)
	if len(batches) != 1 || len(batches[0].Objects) != 1 {
		t.Fatalf("CreateBatches: %+v", batches)
	}
	batchPath, err := batcher.writeBatchFile(batches[0])
	if err != nil || !fileutil.Exists(batchPath) {
		t.Fatalf("writeBatchFile: path=%q err=%v", batchPath, err)
	}
	jobData := batcher.buildSchedulerJobData("SCH-AUTOFIX-1", batches[0], "zqk", []string{"system", "auto-fix-batch"}, time.Now())
	if jobData[objects.FieldKeyKind] != objects.KindSchedulerJob || jobData[objects.FieldKeyJobType] != autoFixJobTypeRunWrapper {
		t.Fatalf("unexpected scheduler job data: %v", jobData)
	}
	var out bytes.Buffer
	writeSnapshotNotice(&out, logger, "notice %d", 1)
	if !strings.Contains(out.String(), "notice 1") {
		t.Fatalf("unexpected snapshot notice: %q", out.String())
	}
}
