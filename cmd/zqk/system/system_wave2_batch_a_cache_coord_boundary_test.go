package system

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave2LoggingCacheStrategy struct {
	name  string
	level logging.LogLevel
}

func (s *wave2LoggingCacheStrategy) ShouldTrack(id string) bool { return id == "TRACK-1" }
func (s *wave2LoggingCacheStrategy) OnCacheMiss(_ string, _ int) (bool, logging.LogLevel, string) {
	return true, s.level, "miss"
}
func (s *wave2LoggingCacheStrategy) OnCacheHit(_ string) (bool, logging.LogLevel, string) {
	return true, s.level, "hit"
}
func (s *wave2LoggingCacheStrategy) OnCacheLoad(_ string, _ int) (bool, logging.LogLevel, string) {
	return true, s.level, "load"
}
func (s *wave2LoggingCacheStrategy) Name() string { return s.name }

func TestWave2SystemBatchA_CacheItemStrategiesAndRegistry(t *testing.T) {
	diag := NewDiagnosticCacheItemStrategy("diag-1", []string{"OBJ-1"})
	if !diag.ShouldTrack("OBJ-1") || diag.ShouldTrack("OBJ-2") || diag.Name() != "diag-1" {
		t.Fatalf("unexpected diagnostic strategy state")
	}
	if ok, lvl, msg := diag.OnCacheMiss("OBJ-1", 5); !ok || lvl != logging.WarnLevel || msg == "" {
		t.Fatalf("diag OnCacheMiss mismatch: ok=%v lvl=%v msg=%q", ok, lvl, msg)
	}
	if ok, lvl, msg := diag.OnCacheHit("OBJ-1"); ok {
		t.Fatalf("diag OnCacheHit should be false: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := diag.OnCacheLoad("OBJ-1", 5); !ok {
		t.Fatalf("diag OnCacheLoad should be true: lvl=%v msg=%q", lvl, msg)
	}

	pref := NewPrefixBasedCacheItemStrategy("pref-1", "REQ-", logging.InfoLevel)
	suf := NewSuffixBasedCacheItemStrategy("suf-1", "-END", logging.ErrorLevel)
	noop := NewNoOpCacheItemStrategy("noop-1")
	if !pref.ShouldTrack("REQ-1") || !suf.ShouldTrack("X-END") || noop.ShouldTrack("X") {
		t.Fatalf("pattern/noop track mismatch")
	}
	if pref.Name() != "pref-1" || suf.Name() != "suf-1" || noop.Name() != "noop-1" {
		t.Fatalf("strategy names mismatch")
	}
	if ok, lvl, msg := pref.OnCacheMiss("REQ-1", 1); !ok {
		t.Fatalf("pref OnCacheMiss should be true: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := pref.OnCacheHit("REQ-1"); ok {
		t.Fatalf("pref OnCacheHit should be false: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := pref.OnCacheLoad("REQ-1", 1); ok {
		t.Fatalf("pref OnCacheLoad should be false: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := noop.OnCacheMiss("X", 1); ok {
		t.Fatalf("noop miss should be false: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := noop.OnCacheHit("X"); ok {
		t.Fatalf("noop hit should be false: lvl=%v msg=%q", lvl, msg)
	}
	if ok, lvl, msg := noop.OnCacheLoad("X", 1); ok {
		t.Fatalf("noop load should be false: lvl=%v msg=%q", lvl, msg)
	}

	reg := NewCacheItemStrategyRegistry()
	logger := logging.GetLoggerFromProfile("system")
	reg.HandleCacheMiss("UNTRACKED", 1, logger)
	reg.HandleCacheHit("UNTRACKED", logger)
	reg.HandleCacheLoad("UNTRACKED", 1, logger)
	for _, lvl := range []logging.LogLevel{logging.DebugLevel, logging.InfoLevel, logging.WarnLevel, logging.ErrorLevel} {
		reg.RegisterStrategy(&wave2LoggingCacheStrategy{name: "custom", level: lvl})
	}
	reg.HandleCacheMiss("TRACK-1", 3, logger)
	reg.HandleCacheHit("TRACK-1", logger)
	reg.HandleCacheLoad("TRACK-1", 3, logger)
}

func TestWave2SystemBatchA_CacheStrategyConfigAndCoordinators(t *testing.T) {
	if got := parseCommaSeparatedList(""); got != nil {
		t.Fatalf("expected nil for empty list, got %v", got)
	}
	got := parseCommaSeparatedList(" REQ-1 , , CRIT-2 ")
	if len(got) != 2 || got[0] != "REQ-1" || got[1] != "CRIT-2" {
		t.Fatalf("parseCommaSeparatedList: %v", got)
	}
	t.Setenv("ZQK_CACHE_DIAGNOSTIC_ENABLED", "true")
	t.Setenv("ZQK_CACHE_DIAGNOSTIC_OBJECTS", "REQ-9,CRIT-9")
	t.Setenv("ZQK_CACHE_DIAGNOSTIC_PREFIXES", "REQ-,CRIT-")
	RegisterDefaultDiagnosticStrategies()

	root := newSystemWave2TempRoot(t)
	ctx := context.Background()
	stub := &systemWave2FuncStorage{}
	emitValidationInputDebugViaCoordinator(ctx, root, stub, "POL-1", map[string]any{objects.FieldKeyBody: "hello"}, "f.yaml", "system")
	emitValidationResultDebugViaCoordinator(ctx, root, stub, "POL-1", errors.New("val err"), 1, 0, nil, "system")
	emitValidationResultDebugViaCoordinator(ctx, root, stub, "POL-1", nil, 1, 1, []map[string]any{{objects.FieldKeyField: "id", "message": "bad", "validation_rule": "req"}}, "system")

	emitSemaphoreFullWarningViaCoordinator(ctx, root, stub, "op1", "OBJ-1", 5, 2, "system")
	emitValidationTimeoutViaCoordinator(ctx, root, stub, "op2", "OBJ-1", time.Second, "system")
	emitFileReadErrorViaCoordinator(ctx, root, stub, "op3", "OBJ-1", "a.yaml", errors.New("read fail"), "system")

	emitAuditBufferFlushEventViaCoordinator(ctx, root, stub, "op4", "flush", eventStatusComplete, "gk", "evt", "goal", 3, "1h", time.Millisecond, nil)
	emitAutoFixAppliedViaCoordinator(ctx, root, stub, "op5", "G-1", objects.KindGoal, []string{"f1"}, "system")
	emitAutoFixStoredViaCoordinator(ctx, root, stub, "op6", "G-1", objects.KindGoal, []string{"f1"}, "meta", "system")
	emitAutoFixCollectedViaCoordinator(ctx, root, stub, "op7", "G-1", objects.KindGoal, []string{"f1"}, "system")
	emitAutoFixConversionIssueViaCoordinator(ctx, root, stub, "op8", "G-1", objects.KindGoal, "meta", "system")

	if loader := NewAutoFixRuleLoader(); loader == nil {
		t.Fatal("expected non-nil AutoFixRuleLoader")
	}
	if GetAutoFixRuleLoader() == nil {
		t.Fatal("expected non-nil global AutoFixRuleLoader")
	}
	sub := NewCacheEventSubscriber(root)
	sub.Deactivate()
	if sub.IsActive() {
		t.Fatal("expected CacheEventSubscriber to be inactive after Deactivate")
	}
}

func TestWave2SystemBatchA_HashPoolDuplicateCacheAndScanner(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	ctx := context.Background()
	pool := &directoryRegistryPool{}
	if _, ok := pool.Get(objects.KindGoal, root); ok {
		t.Fatal("expected empty pool miss")
	}
	reg := pool.GetOrCreate(ctx, objects.KindGoal, root)
	if reg == nil {
		t.Fatal("expected registry from pool")
	}
	if got, ok := pool.Get(objects.KindGoal, root); !ok || got == nil {
		t.Fatal("expected pool hit")
	}
	pool.SetByKind(objects.KindGoal, reg)
	if regByKind := pool.GetOrCreate(ctx, objects.KindGoal, ""); regByKind == nil {
		t.Fatal("expected GetOrCreate with empty dir")
	}
	if _, ok := pool.GetByKind(objects.KindGoal); !ok {
		t.Fatal("expected GetByKind hit")
	}
	pool.Delete(objects.KindGoal, root)
	if _, ok := pool.Get(objects.KindGoal, root); ok {
		t.Fatal("expected miss after Delete")
	}

	hcache := NewHashRegistryCache()
	hcache.Set(objects.KindGoal, reg)
	hcache.Reload(objects.KindGoal)
	hcache.ReloadAll()
	hcache.Delete(objects.KindGoal)
	if _, ok := hcache.Get(objects.KindGoal); ok {
		t.Fatal("expected miss after HashRegistryCache Delete")
	}

	ClearCASDuplicateIDInventoryCache(root)
	ClearAllCASDuplicateIDInventoryCaches()

	var sink noopMetricsSink
	sink.RecordStage(ctx, "k", "s", time.Millisecond, nil)
	sink.RecordStageWithBuckets(ctx, "k", "s", time.Millisecond, nil, map[string]string{"a": "b"})

	scanner := NewValidationScannerForScheduler()
	if n, err := scanner.EnqueueAll(ctx, ""); err != nil || n != 0 {
		t.Fatalf("empty root EnqueueAll: n=%d err=%v", n, err)
	}
	if n, err := scanner.EnqueueAll(ctx, root); err != nil || n != 0 {
		t.Fatalf("unpopulated cache EnqueueAll: n=%d err=%v", n, err)
	}
	filePath := filepath.Join(root, "goal.yaml")
	if err := fileutil.WriteFile(filePath, []byte("id: G-SCAN1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write goal.yaml: %v", err)
	}
	cache := GetGlobalObjectIDCache()
	cache.Set("G-SCAN1", &ObjectIDCacheEntry{ID: "G-SCAN1", Kind: objects.KindGoal, FilePath: filePath})
	t.Cleanup(func() { cache.Clear() })
	if _, err := scanner.EnqueueAll(ctx, root); err != nil {
		t.Fatalf("populated cache EnqueueAll: %v", err)
	}
	fs, err := snapshotStorageFactoryProvider(ctx, root)
	if err == nil && fs != nil {
		if fsp, ok := fs.GetStorage().(*storage.FileObjectStorage); ok {
			t.Cleanup(func() { shutdownStorageProvider(fsp) })
			emitListingIndexBatchEventViaCoordinator(ctx, root, fsp, objects.KindGoal, 2, time.Millisecond, eventStatusComplete, nil)
			emitListingIndexBatchEventViaCoordinator(ctx, root, fsp, objects.KindGoal, 2, time.Millisecond, eventStatusError, errors.New("idx err"))
			emitListingIndexStateChangeEventViaCoordinator(ctx, root, fsp, "flushed")
		}
	}
}

func TestWave2SystemBatchA_SpecWriterAndFieldOperations(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if _, err := NewSpecWriter(root, "sys", nil); err == nil {
		t.Fatal("expected error when specs dir missing")
	}
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	sw, err := NewSpecWriter(root, "sys", &systemWave2FuncStorage{})
	if err != nil {
		t.Fatalf("NewSpecWriter: %v", err)
	}
	spec := &objects.Spec{Ontology: "wave2_test_kind", Fields: map[string]any{}}
	ops := []FieldOperation{
		{Operation: FieldOpCreate, FieldName: "alpha", FieldDef: map[string]any{"type": "string"}},
		{Operation: FieldOpModify, FieldName: "alpha", FieldDef: map[string]any{"type": "integer"}, BreakingChange: true, Reason: "type change", MigrationNotes: "cast"},
		{Operation: FieldOpDeprecate, FieldName: "alpha", ReplacedBy: "beta", Reason: "renamed"},
		{Operation: FieldOpArchive, FieldName: "alpha", Reason: "old"},
		{Operation: FieldOpDelete, FieldName: "alpha", ReplacedBy: "beta", Reason: "removed"},
	}
	bc, err := sw.applyFieldOperationsBatch(spec, ops)
	if err != nil || bc != 1 {
		t.Fatalf("applyFieldOperationsBatch: bc=%d err=%v", bc, err)
	}
	if _, err := sw.applyFieldOperation(spec, &FieldOperation{Operation: "bogus", FieldName: "alpha"}); err == nil {
		t.Fatal("expected unknown operation error")
	}
	if err := sw.createField(spec, &FieldOperation{FieldName: "alpha"}); err == nil {
		t.Fatal("expected duplicate field error")
	}
	if _, err := sw.getFieldMap(&objects.Spec{}, "missing"); err == nil {
		t.Fatal("expected nil fields error")
	}
	if _, err := sw.getFieldMap(&objects.Spec{Fields: map[string]any{"bad": "str"}}, "bad"); err == nil {
		t.Fatal("expected non-map field error")
	}
	if err := sw.WriteSpec("wave2_test_kind", spec); err != nil {
		t.Fatalf("WriteSpec: %v", err)
	}
	sw.recordSpecChangeMetrics("wave2_test_kind", 5, 1, time.Millisecond)

	oldSpec := &objects.Spec{Fields: map[string]any{"kept": map[string]any{"type": "string"}, "gone": map[string]any{"type": "string"}}}
	newSpec := &objects.Spec{Fields: map[string]any{"kept": map[string]any{"type": "integer"}, "added": map[string]any{"type": "string"}}}
	changes, err := sw.GetFieldChanges(oldSpec, newSpec)
	if err != nil || len(changes) != 3 {
		t.Fatalf("GetFieldChanges: len=%d err=%v", len(changes), err)
	}
}

func TestWave2SystemBatchA_RunFieldOperationAndLoadDef(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	t.Chdir(root)
	if _, err := loadFieldOperationDefinition("goal", "missing_f"); err == nil {
		t.Fatal("expected missing field def file error")
	}
	badFile := filepath.Join(root, "goal_field_bad.yaml")
	if err := fileutil.WriteFile(badFile, []byte(":::bad_yaml\n\t["), paths.FilePerm600); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := loadFieldOperationDefinition("goal", "bad"); err == nil {
		t.Fatal("expected yaml parse error")
	}
	goodFile := filepath.Join(root, "goal_field_custom_f.yaml")
	if err := fileutil.WriteFile(goodFile, []byte("type: string\nrequired: false\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write good yaml: %v", err)
	}
	def, err := loadFieldOperationDefinition("goal", "custom_f")
	if err != nil || def["type"] != "string" {
		t.Fatalf("loadFieldOperationDefinition: def=%v err=%v", def, err)
	}

	cmdNoArgs := &cobra.Command{Use: "test"}
	cli.SetContext(cmdNoArgs, cli.ContextForProjectRoot(root))
	if err := runFieldOperation(cmdNoArgs, root, "custom_f", "create", false, "r", "", "", true, false, false); err == nil {
		t.Fatal("expected ontology required error")
	}
	cmdDry := &cobra.Command{Use: "test"}
	cli.SetContext(cmdDry, cli.ContextForProjectRoot(root))
	if err := cmdDry.Flags().Parse([]string{"goal"}); err != nil {
		t.Fatalf("parse args: %v", err)
	}
	if err := runFieldOperation(cmdDry, root, "custom_f", "create", false, "r", "", "", true, false, false); err != nil {
		t.Fatalf("runFieldOperation dry-run: %v", err)
	}
	if err := validateSpecAfterFieldOperation("nonexistent_ontology_wave2"); err == nil {
		t.Fatal("expected error validating missing ontology")
	}
}
