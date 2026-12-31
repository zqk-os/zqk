package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPlan370Group09_RPNEvaluator_Evaluate(t *testing.T) {
	pt := TSDBPoint{
		Fields: map[string]any{"f": 10.0, "i": 4, "s": "2", "bad": "abc"},
		Tags:   map[string]string{"t": "5", "badtag": "xyz"},
	}
	cases := []struct {
		name    string
		expr    string
		want    bool
		wantErr bool
	}{
		{"empty", "", true, false},
		{"add_eq_true", "f i + 14 ==", true, false},
		{"sub_gt_false", "f i - 10 >", false, false},
		{"mul_lt_true", "s t * 11 <", true, false},
		{"div_ge_true", "f s / 5 >=", true, false},
		{"le_true", "i f <=", true, false},
		{"div_zero", "f 0 /", false, true},
		{"few_operands", "1 +", false, true},
		{"extra_stack", "1 2", false, true},
		{"bad_field_str", "bad 1 +", false, true},
		{"bad_tag_str", "badtag 1 +", false, true},
		{"missing_var", "nope 1 +", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewRPNEvaluator(tc.expr).Evaluate(pt)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	_, err := evalRPNOperator("?", 1, 2)
	require.Error(t, err)
}

func TestPlan370Group09_RuntimeDeltaCurrentState(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, WriteRuntimeDeltaCurrentState(root, objects.KindZqkSession, "SES-1", []byte("id: SES-1\nstatus: active\n")))
	got := ReadRuntimeDeltaCurrentState(root, objects.KindZqkSession, "SES-1")
	require.NotNil(t, got)
	assert.Equal(t, "SES-1", got[objects.FieldKeyID])

	assert.Nil(t, ReadRuntimeDeltaCurrentState(root, objects.KindZqkSession, "MISSING"))
	require.NoError(t, WriteRuntimeDeltaCurrentState(root, objects.KindZqkSession, "BAD", []byte(":::\n\t[")))
	assert.Nil(t, ReadRuntimeDeltaCurrentState(root, objects.KindZqkSession, "BAD"))

	require.NoError(t, RemoveRuntimeDeltaCurrentState("", "k", "id"))
	require.NoError(t, RemoveRuntimeDeltaCurrentState(root, objects.KindZqkSession, "SES-1"))
	require.NoError(t, RemoveRuntimeDeltaCurrentState(root, objects.KindZqkSession, "SES-1"))
	assert.Nil(t, ReadRuntimeDeltaCurrentState(root, objects.KindZqkSession, "SES-1"))

	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600))
	require.Error(t, WriteRuntimeDeltaCurrentState(blocker, objects.KindZqkSession, "SES-2", []byte("id: SES-2\n")))
}

func TestPlan370Group09_RuntimeDeltaConfig(t *testing.T) {
	root := t.TempDir()
	assert.False(t, RuntimeDeltaEnabledForKind("", objects.KindZqkSession))
	assert.False(t, RuntimeDeltaEnabledForKind(root, ""))
	assert.False(t, RuntimeDeltaEnabledForKind(root, objects.KindZqkSession))
	assert.Empty(t, RuntimeDeltaEnabledKindsList(root))
	assert.False(t, updateIsRuntimeDeltaOnly(root, objects.KindZqkSession, map[string]any{}))

	cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaKindsConfigFile), []byte(":::bad"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaFieldsConfigFile), []byte(":::bad"), paths.FilePerm600))
	assert.Empty(t, loadRuntimeDeltaKindsConfig(root))
	assert.Empty(t, loadRuntimeDeltaFieldsConfig(root))

	kindsYAML := "kinds:\n  - kind: zqk_session\n  - kind: \"\"\n"
	fieldsYAML := "zqk_session:\n  - status\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaKindsConfigFile), []byte(kindsYAML), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaFieldsConfigFile), []byte(fieldsYAML), paths.FilePerm600))

	assert.True(t, RuntimeDeltaEnabledForKind(root, objects.KindZqkSession))
	assert.Equal(t, []string{objects.KindZqkSession}, RuntimeDeltaEnabledKindsList(root))
	assert.True(t, updateIsRuntimeDeltaOnly(root, objects.KindZqkSession, map[string]any{
		ConstMiscExpectedUpdatedAt: "2026-01-01T00:00:00Z",
		objects.FieldKeyStatus:     "active",
	}))
	assert.False(t, updateIsRuntimeDeltaOnly(root, objects.KindZqkSession, map[string]any{"title": "nope"}))
	noFieldsRoot := t.TempDir()
	noFieldsCfg := filepath.Join(noFieldsRoot, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(noFieldsCfg, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(noFieldsCfg, runtimeDeltaKindsConfigFile), []byte("kinds:\n  - kind: custom_empty\n"), paths.FilePerm600))
	assert.False(t, updateIsRuntimeDeltaOnly(noFieldsRoot, "custom_empty", map[string]any{"status": "active"}))
}

func TestPlan370Group09_RuntimeDeltaGC(t *testing.T) {
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	resMissing := GCRuntimeDeltaCurrentForKind(root, objects.KindSchedulerJob)
	assert.Equal(t, 0, resMissing.Errors)
	assert.Equal(t, 0, resMissing.FilesRemoved)

	dir := runtimeDeltaCurrentDir(root, objects.KindSchedulerJob)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "note.txt"), []byte("ignore"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "SCH-GHOST-1.yml"), []byte("id: SCH-GHOST-1\n"), paths.FilePerm600))

	res := GCRuntimeDeltaCurrentForKind(root, objects.KindSchedulerJob)
	assert.Equal(t, 1, res.FilesRemoved)
	assert.Equal(t, 0, res.Errors)
	assert.Equal(t, "a", trimYAMLExt("a.yaml"))
	assert.Equal(t, "b", trimYAMLExt("b.yml"))
	assert.Equal(t, "", trimYAMLExt("c.json"))

	badRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm600))
	assert.Equal(t, 1, GCRuntimeDeltaCurrentForKind(badRoot, objects.KindSchedulerJob).Errors)
}

func setupGroup09RuntimeDeltaRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	return root
}

func TestPlan370Group09_RuntimeDeltaMigration(t *testing.T) {
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)

	assert.Equal(t, 0, BackfillRuntimeDeltaCurrentForKind(root, objects.KindGoal).Scanned)

	cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaKindsConfigFile), []byte("kinds:\n  - kind: custom_rt\n"), paths.FilePerm600))
	assert.Equal(t, 0, BackfillRuntimeDeltaCurrentForKind(root, "custom_rt").Created)

	root2 := setupGroup09RuntimeDeltaRoot(t)
	WriteRuntimeDeltaKindsConfigForTest(t, root2)
	fos, err := NewFileObjectStorageForTest(root2)
	require.NoError(t, err)
	ctx := context.Background()
	defer func() {
		if sErr := fos.Shutdown(ctx); sErr != nil {
			t.Log(sErr)
		}
	}()
	sec := pkgctx.NewSystemSecurityContext()
	err = fos.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:                 "SCH-MIG-001",
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:              "Migration Job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            "cache_prewarm",
		objects.FieldKeyTriggerType:        "timer",
		objects.FieldKeyScheduleExpression: "*/5 * * * *",
		objects.FieldKeyCategory:           "maintenance",
		objects.FieldKeyExecutionMode:      "reusable",
		objects.FieldKeyEnabled:            true,
		objects.FieldKeyCreatedAt:          "2030-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:          "ACC-SYSTEM",
		objects.FieldKeyOriginProject:      "zqk",
		objects.FieldKeyOriginSystem:       "zqk",
	})
	require.NoError(t, err)
	require.NoError(t, RemoveRuntimeDeltaCurrentState(root2, objects.KindSchedulerJob, "SCH-MIG-001"))

	res := BackfillRuntimeDeltaCurrentForKind(root2, objects.KindSchedulerJob)
	assert.Equal(t, 1, res.Created)
	res2 := BackfillRuntimeDeltaCurrentForKind(root2, objects.KindSchedulerJob)
	assert.Equal(t, 1, res2.Skipped)

	require.Equal(t, 0, GCRuntimeDeltaCurrentForKind(root2, objects.KindSchedulerJob).FilesRemoved)

	// Hit WriteRuntimeDeltaCurrentState error branch in BackfillRuntimeDeltaCurrentForKind.
	require.NoError(t, RemoveRuntimeDeltaCurrentState(root2, objects.KindSchedulerJob, "SCH-MIG-001"))
	overlayDir := runtimeDeltaCurrentDir(root2, objects.KindSchedulerJob)
	require.NoError(t, fileutil.RemoveAll(overlayDir))
	require.NoError(t, fileutil.WriteFile(overlayDir, []byte("blocker"), paths.FilePerm600))
	assert.Equal(t, 1, BackfillRuntimeDeltaCurrentForKind(root2, objects.KindSchedulerJob).Failures)
}

func newGroup09RTStorage(t *testing.T, root string) (*FileObjectStorage, context.Context) {
	t.Helper()
	cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaKindsConfigFile), []byte("kinds:\n  - kind: goal\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cfgDir, runtimeDeltaFieldsConfigFile), []byte("goal:\n  - nonexistent_runtime_field\n"), paths.FilePerm600))
	fos, err := NewFileObjectStorageForTest(root)
	require.NoError(t, err)
	ctx := context.Background()
	// register cleanup
	t.Cleanup(func() {
		if sErr := fos.Shutdown(ctx); sErr != nil {
			t.Log(sErr)
		}
	})
	return fos, ctx
}

func TestPlan370Group09_RuntimeDeltaMigrationNoRuntimeFields(t *testing.T) {
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	fos, ctx := newGroup09RTStorage(t, root)
	require.NoError(t, fos.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            "GOAL-MIG-NORT",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:         "No Runtime Fields",
		objects.FieldKeyDescription:   "Goal without runtime fields",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeyCreatedAt:     "2030-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:     "ACC-TEST",
	}))
	res := BackfillRuntimeDeltaCurrentForKind(root, objects.KindGoal)
	assert.Equal(t, 1, res.Skipped)
	assert.Equal(t, 0, res.Created)
}

func TestPlan370Group09_ScenarioAdaptor(t *testing.T) {
	chain, err := NewAdaptorChain([]string{"id_remap", "fieldoverride", "pii_filter", "namespace", "statepreserve"}, nil)
	require.NoError(t, err)
	out, err := chain.Apply(map[string]any{objects.FieldKeyID: "X1", objects.FieldKeyStatus: "active"})
	require.NoError(t, err)
	assert.Equal(t, "exploring", out[objects.FieldKeyStatus])

	chain2, err := NewAdaptorChain([]string{"idremap", "fieldoverride", "piifilter", "namespace_adaptor", "state_preserve"}, &AdaptorConfig{
		IDPrefix:       "T-",
		Namespace:      "ns:test",
		FieldOverrides: map[string]any{"title": "Overridden"},
		ExcludePII:     true,
		PreserveState:  true,
	})
	require.NoError(t, err)
	out2, err := chain2.Apply(map[string]any{
		objects.FieldKeyID:     "NODASH",
		objects.FieldKeyStatus: "ready",
		"custom_PII_val":       "secret",
	})
	require.NoError(t, err)
	assert.Equal(t, "T-001", out2[objects.FieldKeyID])
	assert.Equal(t, "Overridden", out2["title"])
	assert.Equal(t, "ns:test", out2[objects.FieldKeyNamespaceID])
	assert.Equal(t, "ready", out2[objects.FieldKeyStatus])
	assert.NotContains(t, out2, "custom_PII_val")

	assert.Equal(t, "id-remap", (&IDRemappingAdaptor{}).Name())
	assert.Equal(t, ConstMiscFieldOverride, (&FieldOverrideAdaptor{}).Name())
	assert.Equal(t, "pii-filter", (&PIIFilterAdaptor{}).Name())
	assert.Equal(t, scenarioAdaptorNameNamespace, (&NamespaceAdaptor{}).Name())
	assert.Equal(t, ConstMiscStatePreserve, (&StatePreservationAdaptor{}).Name())

	_, err = (&IDRemappingAdaptor{}).Adapt(map[string]any{}, &AdaptorConfig{IDPrefix: "T-"})
	require.NoError(t, err)
	_, err = (&FieldOverrideAdaptor{}).Adapt(map[string]any{}, nil)
	require.NoError(t, err)
	_, err = (&PIIFilterAdaptor{}).Adapt(map[string]any{}, nil)
	require.NoError(t, err)
	_, err = (&NamespaceAdaptor{}).Adapt(map[string]any{}, nil)
	require.NoError(t, err)
	_, err = (&StatePreservationAdaptor{}).Adapt(map[string]any{}, nil)
	require.NoError(t, err)
}

type plan370FailScheduler struct{}

func (s *plan370FailScheduler) TriggerJob(context.Context, string) error { return errors.New("boom") }
func (s *plan370FailScheduler) TriggerJobByEvent(context.Context, string, string, map[string]any) error {
	return errors.New("event boom")
}
func (s *plan370FailScheduler) TriggerJobByLifecycle(context.Context, string, string, string, map[string]any) error {
	return errors.New("lifecycle boom")
}

type plan370PassScheduler struct{}

func (s *plan370PassScheduler) TriggerJob(context.Context, string) error { return nil }
func (s *plan370PassScheduler) TriggerJobByEvent(context.Context, string, string, map[string]any) error {
	return nil
}
func (s *plan370PassScheduler) TriggerJobByLifecycle(context.Context, string, string, string, map[string]any) error {
	return nil
}

func TestPlan370Group09_SchedulerIntegration(t *testing.T) {
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	fos, err := NewFileObjectStorageForTest(root)
	require.NoError(t, err)
	defer func() {
		if sErr := fos.Shutdown(context.Background()); sErr != nil {
			t.Log(sErr)
		}
	}()
	ctx := context.Background()

	sjmPass := NewSchedulerJobManager(fos, &plan370PassScheduler{})
	require.NoError(t, sjmPass.ScheduleCacheInvalidation(ctx, []string{"GOAL-1"}, "pass"))
	require.NoError(t, sjmPass.ScheduleCascadeUpdate(ctx, "GOAL-1", objects.KindGoal, "nullify", []string{"BLI-1"}))
	require.NoError(t, sjmPass.ScheduleOperation(ctx, "create", "GOAL-1", objects.KindGoal, nil))

	sjmFail := NewSchedulerJobManager(fos, &plan370FailScheduler{})
	require.NoError(t, sjmFail.ScheduleCacheInvalidation(ctx, []string{"GOAL-1"}, "fallback"))
	require.NoError(t, sjmFail.ScheduleCascadeUpdate(ctx, "GOAL-1", objects.KindGoal, "set_null", []string{"BLI-MISSING"}))
	require.Error(t, sjmFail.ScheduleOperation(ctx, "create", "GOAL-1", objects.KindGoal, nil))

	sjmDirect := GetSchedulerJobManager(fos)
	require.NoError(t, sjmDirect.ScheduleCascadeUpdate(ctx, "GOAL-1", objects.KindGoal, "set_null", []string{"BLI-MISSING"}))
	require.NoError(t, sjmDirect.ScheduleCascadeUpdate(ctx, "GOAL-1", objects.KindGoal, "delete", []string{"BLI-MISSING"}))
	require.Error(t, sjmDirect.ScheduleCascadeUpdate(ctx, "GOAL-1", objects.KindGoal, "invalid", nil))

	prev := GetCacheOperationHandler()
	SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return errors.New("cache err") })
	defer SetCacheOperationHandler(prev)
	require.NoError(t, sjmDirect.ScheduleCacheInvalidation(ctx, []string{"GOAL-1"}, "test"))
}

func TestPlan370Group09_ReverseRefIndexSync(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	defer StopReverseReferenceIndexPersistForTest(root1)
	defer StopReverseReferenceIndexPersistForTest(root2)

	BindReverseReferenceIndexProjectRoot("")
	BindReverseReferenceIndexProjectRoot(root1)
	BindReverseReferenceIndexProjectRoot(root2)

	assert.False(t, isTestProjectRootUnbound(""))
	markTestProjectRootUnbound(root1)
	assert.True(t, isTestProjectRootUnbound(root1))
	unmarkTestProjectRootUnbound(root1)
	assert.False(t, isTestProjectRootUnbound(root1))

	stopDebouncedCachePersistenceForTestShutdown("")
	stopDebouncedCachePersistenceForTestShutdown(root1)

	idx := GetGlobalReverseReferenceIndex()
	WarmReverseReferenceIndex(root2)
	reloadReverseReferenceIndexIfDiskChanged(nil, root2)
	reloadReverseReferenceIndexIfDiskChanged(idx, "")
	reloadReverseReferenceIndexIfDiskChanged(idx, root2)

	idx.AddReference("BLI-1", "GOAL-1")
	idx.isReady.Store(true)
	afterReverseReferenceIndexMutationForProject(root2)
	idx.isReady.Store(false)
	afterReverseReferenceIndexMutationForProject(root2)
	idx.isReady.Store(true)
	afterReverseReferenceIndexMutationForProject(root2)
	require.NoError(t, FlushPendingReverseReferenceIndexPersistForProject(""))
	FlushReverseReferenceIndexPersist()

	cachePath := idx.getCacheFilePath(root2)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"version":1}`), paths.FilePerm600))
	idx.setCacheFingerprint(1, 1)
	reloadReverseReferenceIndexIfDiskChanged(idx, root2)
	StopReverseReferenceIndexPersistForTest("")
}

func TestPlan370Group09_ReverseRefIndexSync_ErrorsAndHelpers(t *testing.T) {
	root := t.TempDir()
	defer StopReverseReferenceIndexPersistForTest(root)

	BindReverseReferenceIndexProjectRoot(root)
	assert.Equal(t, root, resolveReverseReferenceProjectRoot(""))
	assert.NotNil(t, resolveReverseReferenceIndexForSave(t.TempDir()))
	assert.Equal(t, root, resolveFlushTargetRoot(""))

	logReverseReferenceSaveErr(nil)
	logReverseReferenceSaveErr(errors.New("save failed"))
	FlushPendingReverseReferenceIndexPersist()

	idx := GetGlobalReverseReferenceIndex()
	idx.isReady.Store(false)
	cachePath := idx.getCacheFilePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(cachePath, []byte("{bad json"), paths.FilePerm600))
	ensureReverseReferenceIndexLoadedForIndex(idx, root)

	badRoot := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm600))
	BindReverseReferenceIndexProjectRoot(badRoot)
	GetGlobalReverseReferenceIndex().isReady.Store(true)
	require.Error(t, persistReverseReferenceIndexSnapshot(badRoot, true))
	require.NoError(t, persistReverseReferenceIndexSnapshot("", true))

	// Exercise deferred load empty root, unbound flush, and symlink root key paths.
	idx.deferredRoot.Store("")
	idx.deferredLoad.Store(true)
	idx.loadDeferredReverseReferenceIndex()
	symRoot := filepath.Join(t.TempDir(), "sym")
	require.NoError(t, fileutil.Symlink(root, symRoot))
	markTestProjectRootUnbound(symRoot)
	assert.True(t, isTestProjectRootUnbound(symRoot))
	unmarkTestProjectRootUnbound(symRoot)

	revRefMutationSeq.Add(1)
	markTestProjectRootUnbound(badRoot)
	require.NoError(t, FlushPendingReverseReferenceIndexPersistForProject(badRoot))
	StopReverseReferenceIndexPersistForTest(badRoot)
	FlushReverseReferenceIndexPersist()
	require.NoError(t, persistReverseReferenceIndexSnapshot(root, false))

	idx.isReady.Store(true)
	idx.clearCacheFingerprint()
	reloadReverseReferenceIndexIfDiskChanged(idx, root)
	require.NoError(t, idx.SaveCache(root))
	reloadReverseReferenceIndexIfDiskChanged(idx, root)
}
