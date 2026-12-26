package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave3StrategyStubStorage struct {
	mockObjectStorage
	records   map[string]map[string]any
	readErr   error
	listErr   error
	createErr error
	updateErr error
	deleteErr error
}

func newWave3StrategyStubStorage() *wave3StrategyStubStorage {
	return &wave3StrategyStubStorage{
		records: make(map[string]map[string]any),
	}
}

func (s *wave3StrategyStubStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	id, _ := obj[objects.FieldKeyID].(string)
	s.records[id] = obj
	return nil
}

func (s *wave3StrategyStubStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	rec, ok := s.records[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return rec, nil
}

func (s *wave3StrategyStubStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.records[id] = updates
	return nil
}

func (s *wave3StrategyStubStorage) Delete(_ context.Context, _ *pkgctx.SecurityContext, id string, _ bool) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if _, ok := s.records[id]; !ok {
		return errors.New("not found")
	}
	delete(s.records, id)
	return nil
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave3StrategyStubStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := make([]map[string]any, 0, len(s.records))
	for _, rec := range s.records {
		out = append(out, rec)
	}
	return &QueryResult{Objects: out}, nil
}

type wave3FailingStrategyProvider struct {
	loadAllErr error
	strategies []map[string]any
}

func (p *wave3FailingStrategyProvider) LoadStrategy(_ context.Context, _ string) (map[string]any, error) {
	return nil, errors.New("load strategy failed")
}

func (p *wave3FailingStrategyProvider) LoadAllStrategies(_ context.Context) ([]map[string]any, error) {
	if p.loadAllErr != nil {
		return nil, p.loadAllErr
	}
	return p.strategies, nil
}

func (p *wave3FailingStrategyProvider) LoadStrategiesForKind(_ context.Context, kind string) ([]map[string]any, error) {
	if p.loadAllErr != nil {
		return nil, p.loadAllErr
	}
	return filterStrategiesForKind(p.strategies, kind), nil
}

func (p *wave3FailingStrategyProvider) SaveStrategy(_ context.Context, _ map[string]any) error {
	return errors.New("save strategy failed")
}

func (p *wave3FailingStrategyProvider) DeleteStrategy(_ context.Context, _ string) error {
	return errors.New("delete strategy failed")
}

func (p *wave3FailingStrategyProvider) GetBackendType() string { return "stub" }

func setupWave3TestRoot(t *testing.T) string {
	t.Helper()
	testRoot, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	require.NotNil(t, fos)
	require.NotNil(t, secCtx)
	return testRoot
}

func newWave3BucketStrategyRegistryForTest(t *testing.T) (context.Context, *DefaultBucketStrategyRegistry) {
	t.Helper()
	ctx := context.Background()
	reg, err := NewDefaultBucketStrategyRegistryWithProvider(ctx, &wave3FailingStrategyProvider{})
	require.NoError(t, err)
	return ctx, reg
}

func writeWave3BucketingConfig(t *testing.T, root, content string) *BucketingConfigRegistry {
	t.Helper()
	cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(content), paths.FilePerm644))
	reg := NewBucketingConfigRegistry(root)
	require.NoError(t, reg.Load())
	return reg
}

func makeWave3BucketStrategyObj(id, strategyType, field, format string, enabled bool, appliesTo []any) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindBucketingStrategy,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStrategyType:  strategyType,
		objects.FieldKeyStrategyName:  id,
		objects.FieldKeyField:         field,
		objects.FieldKeyFormat:        format,
		objects.FieldKeyEnabled:       enabled,
		objects.FieldKeyAppliesTo:     appliesTo,
	}
}

func verifyWave3StrategyProviderCRUD(t *testing.T, provider BucketStrategyStorageProvider, stub *wave3StrategyStubStorage, wantBackend string) {
	t.Helper()
	ctx := context.Background()
	assert.Equal(t, wantBackend, provider.GetBackendType())

	require.Error(t, provider.SaveStrategy(ctx, map[string]any{"kind": objects.KindBucketingStrategy}))

	strat := makeWave3BucketStrategyObj("STRAT-CRUD-1", StrategyTypeChronological, objects.FieldKeyCreatedAt, "2006-01", true, []any{objects.KindGoal})
	require.NoError(t, provider.SaveStrategy(ctx, strat))

	loaded, err := provider.LoadStrategy(ctx, "STRAT-CRUD-1")
	require.NoError(t, err)
	assert.Equal(t, "STRAT-CRUD-1", loaded[objects.FieldKeyID])

	strat[objects.FieldKeyFormat] = "2006-01-02"
	require.NoError(t, provider.SaveStrategy(ctx, strat))

	all, err := provider.LoadAllStrategies(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	forKind, err := provider.LoadStrategiesForKind(ctx, objects.KindGoal)
	require.NoError(t, err)
	assert.Len(t, forKind, 1)

	require.NoError(t, provider.DeleteStrategy(ctx, "STRAT-CRUD-1"))
	require.Error(t, provider.DeleteStrategy(ctx, "STRAT-MISSING"))
	_, err = provider.LoadStrategy(ctx, "STRAT-MISSING")
	require.Error(t, err)

	stub.listErr = errors.New("list failure")
	_, err = provider.LoadAllStrategies(ctx)
	require.Error(t, err)
	_, err = provider.LoadStrategiesForKind(ctx, objects.KindGoal)
	require.Error(t, err)
	stub.listErr = nil

	stub.createErr = errors.New("create failure")
	require.Error(t, provider.SaveStrategy(ctx, strat))
	stub.createErr = nil

	stub.records["STRAT-CRUD-1"] = strat
	stub.updateErr = errors.New("update failure")
	require.Error(t, provider.SaveStrategy(ctx, strat))
	stub.updateErr = nil
}

func TestStorageWave3_BucketingConfig_LoadErrorsAndFallback(t *testing.T) {
	dirCfgRoot := t.TempDir()
	cfgAsDir := filepath.Join(dirCfgRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	require.NoError(t, fileutil.MkdirAll(cfgAsDir, paths.DirPerm755))

	regErr := NewBucketingConfigRegistry(dirCfgRoot)
	require.Error(t, regErr.Load())
	// kindConfigs returns empty map on read error without panicking.
	cfg := regErr.GetConfig(objects.KindAuditEvent)
	assert.Equal(t, BucketingStrategyNone, cfg.Strategy)
	assert.False(t, regErr.IsBucketed(objects.KindAuditEvent))

	// Invalid YAML falls back to built-in defaults cleanly.
	badYAMLRoot := t.TempDir()
	regBad := writeWave3BucketingConfig(t, badYAMLRoot, "storage:\n  bucketing:\n    - [broken\n")
	assert.True(t, regBad.IsBucketed(objects.KindAuditEvent))
	assert.True(t, regBad.IsBucketed(objects.KindChangeJournalEntry))
	assert.True(t, regBad.IsBucketed(objects.KindIntegrityManifest))
}

func TestStorageWave3_BucketingConfig_CategoricalAndHybridPaths(t *testing.T) {
	root := t.TempDir()
	reg := writeWave3BucketingConfig(t, root, `storage:
  bucketing:
    cat_empty_field:
      strategy: categorical
      enabled: true
    cat_with_field:
      strategy: categorical
      category_field: topic
      enabled: true
    hybrid_default_field:
      strategy: hybrid
      category_threshold: 1
      enabled: true
    daily_kind:
      strategy: chronological_daily
      enabled: true
    unknown_strat:
      strategy: mystery_mode
      enabled: true
`)
	baseDir := filepath.Join(root, "objects")

	// Categorical: empty field, missing value, and sanitized value.
	got, err := reg.GetBucketPath("cat_empty_field", map[string]any{"topic": "ops"}, baseDir)
	require.NoError(t, err)
	assert.Equal(t, baseDir, got)

	got, err = reg.GetBucketPath("cat_with_field", map[string]any{"topic": 42}, baseDir)
	require.NoError(t, err)
	assert.Equal(t, baseDir, got)

	got, err = reg.GetBucketPath("cat_with_field", map[string]any{"topic": "alpha/beta:gamma"}, baseDir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(baseDir, "alpha_beta_gamma"), got)

	// Daily with invalid created_at falls back to current UTC date.
	got, err = reg.GetBucketPath("daily_kind", map[string]any{objects.FieldKeyCreatedAt: "not-a-timestamp"}, baseDir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(baseDir, time.Now().UTC().Format("2006-01-02")), got)

	// Unknown strategy hits default branch.
	got, err = reg.GetBucketPath("unknown_strat", map[string]any{objects.FieldKeyCreatedAt: "2026-05-10T01:02:03Z"}, baseDir)
	require.NoError(t, err)
	assert.Equal(t, baseDir, got)
}

func TestStorageWave3_BucketingConfig_HybridThresholdAndDatePaths(t *testing.T) {
	root := t.TempDir()
	reg := writeWave3BucketingConfig(t, root, `storage:
  bucketing:
    hybrid_kind:
      strategy: hybrid
      category_threshold: 1
      enabled: true
    daily_kind:
      strategy: chronological_daily
      enabled: true
    cat_kind:
      strategy: categorical
      category_field: area
      enabled: true
`)
	baseDir := filepath.Join(root, "data")
	monthDir := filepath.Join(baseDir, "2026-03")
	obj := map[string]any{objects.FieldKeyCreatedAt: "2026-03-14T12:00:00Z", "event_type": "sec/login"}

	// Month dir absent -> countFilesInDirectory error -> returns monthDir.
	got, err := reg.GetBucketPath("hybrid_kind", obj, baseDir)
	require.NoError(t, err)
	assert.Equal(t, monthDir, got)

	// Create 1 yaml + 1 yml + 1 txt + 1 subdir -> count == 2 (> threshold 1) -> defaults to event_type.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(monthDir, "nested"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(monthDir, "a.yaml"), []byte("a: 1\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(monthDir, "b.yml"), []byte("b: 2\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(monthDir, "ignore.txt"), []byte("txt"), paths.FilePerm644))

	count, err := countFilesInDirectory(monthDir)
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	got, err = reg.GetBucketPath("hybrid_kind", obj, baseDir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(monthDir, "sec_login"), got)

	// Date paths: daily and default (non-chrono) fallback.
	ts := time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, filepath.Join(baseDir, "2026-03-14"), reg.GetBucketPathForDate("daily_kind", ts, baseDir))
	assert.Equal(t, baseDir, reg.GetBucketPathForDate("cat_kind", ts, baseDir))
	assert.Len(t, []rune(sanitizeCategory(strings.Repeat("é", 120))), 100)
}

func TestStorageWave3_BucketStrategyStorage_ProvidersAndFactory(t *testing.T) {
	graphStub := newWave3StrategyStubStorage()
	verifyWave3StrategyProviderCRUD(t, NewGraphBucketStrategyStorage(graphStub), graphStub, "graph")

	existingStub := newWave3StrategyStubStorage()
	verifyWave3StrategyProviderCRUD(t, NewExistingStorageBucketStrategyProvider(existingStub), existingStub, "file")

	// filterStrategiesForKind handles missing applies_to, non-string entries, and disabled items.
	mixed := []map[string]any{
		{objects.FieldKeyID: "S-NO-APPLIES"},
		{objects.FieldKeyID: "S-DISABLED", objects.FieldKeyAppliesTo: []any{123, objects.KindGoal}, objects.FieldKeyEnabled: false},
		{objects.FieldKeyID: "S-ENABLED", objects.FieldKeyAppliesTo: []any{objects.KindGoal}, objects.FieldKeyEnabled: true},
	}
	filtered := filterStrategiesForKind(mixed, objects.KindGoal)
	require.Len(t, filtered, 1)
	assert.Equal(t, "S-ENABLED", filtered[0][objects.FieldKeyID])

	// BucketStrategyStorageFactory reports both file and graph backends cleanly.
	ctx := context.Background()
	testRoot := setupWave3TestRoot(t)
	factory, err := NewBucketStrategyStorageFactory(ctx, testRoot)
	require.NoError(t, err)
	assert.Equal(t, "file", factory.GetBackendType())
	assert.Equal(t, "file", factory.GetStorageProvider().GetBackendType())

	factory.storage = &GraphObjectStorage{}
	assert.Equal(t, "graph", factory.GetBackendType())
	assert.Equal(t, "graph", factory.GetStorageProvider().GetBackendType())
}

func TestStorageWave3_FileBucketStrategyStorage_CRUDAndErrors(t *testing.T) {
	ctx := context.Background()
	testRoot := setupWave3TestRoot(t)
	fbs := NewFileBucketStrategyStorage(testRoot)
	assert.Equal(t, "file", fbs.GetBackendType())

	require.Error(t, fbs.SaveStrategy(ctx, map[string]any{"kind": objects.KindBucketingStrategy}))

	all, err := fbs.LoadAllStrategies(ctx)
	require.NoError(t, err)
	assert.NotNil(t, all)

	forKind, err := fbs.LoadStrategiesForKind(ctx, objects.KindGoal)
	require.NoError(t, err)
	assert.Empty(t, forKind)

	_, err = fbs.LoadStrategy(ctx, "STRAT-NONEXISTENT-999")
	require.Error(t, err)
	require.Error(t, fbs.DeleteStrategy(ctx, "STRAT-NONEXISTENT-999"))

	// Unwritable/invalid projectRoot surfaces getStorage error across all FileBucketStrategyStorage operations.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm644))
	badRoot := filepath.Join(blockingFile, "nested")
	badFBS := NewFileBucketStrategyStorage(badRoot)

	_, err = badFBS.LoadStrategy(ctx, "STRAT-1")
	require.Error(t, err)
	_, err = badFBS.LoadAllStrategies(ctx)
	require.Error(t, err)
	_, err = badFBS.LoadStrategiesForKind(ctx, objects.KindGoal)
	require.Error(t, err)
	require.Error(t, badFBS.SaveStrategy(ctx, map[string]any{objects.FieldKeyID: "STRAT-1"}))
	require.Error(t, badFBS.DeleteStrategy(ctx, "STRAT-1"))

	_, err = NewBucketStrategyStorageFactory(ctx, badRoot)
	require.Error(t, err)
	_, err = NewDefaultBucketStrategyRegistry(ctx, badRoot)
	require.Error(t, err)
}

func TestStorageWave3_BucketStrategyDefaults_ConvertAndComposite(t *testing.T) {
	ctx := context.Background()
	assert.False(t, IsBucketStrategyRegistryInitializing(ctx))
	initCtx := WithBucketStrategyRegistryInitialization(ctx)
	assert.True(t, IsBucketStrategyRegistryInitializing(initCtx))

	// Provider init failure propagates through NewDefaultBucketStrategyRegistryWithProvider.
	_, err := NewDefaultBucketStrategyRegistryWithProvider(ctx, &wave3FailingStrategyProvider{loadAllErr: errors.New("boom")})
	require.Error(t, err)

	reg, err := NewDefaultBucketStrategyRegistryWithProvider(ctx, &wave3FailingStrategyProvider{})
	require.NoError(t, err)

	// Initializing context short-circuits GetStrategyForKind to (nil, nil).
	stratNil, err := reg.GetStrategyForKind(initCtx, objects.KindGoal)
	require.NoError(t, err)
	assert.Nil(t, stratNil)

	// Sub-kind resolution ("adr" -> "decision") and cache hit.
	s1, err := reg.GetStrategyForKind(ctx, "adr")
	require.NoError(t, err)
	assert.NotNil(t, s1)
	s2, err := reg.GetStrategyForKind(ctx, "adr")
	require.NoError(t, err)
	assert.Equal(t, s1.Name(), s2.Name())
	assert.Equal(t, objects.KindDecision, reg.getBaseKind("adr"))

	// High-volume CAS default ChronoBucketStrategy ParseFunc works.
	chronoDef := reg.determineDefaultStrategy(objects.KindSchedulerJob)
	chrono, ok := chronoDef.(*ChronoBucketStrategy)
	require.True(t, ok)
	parsed, err := chrono.ParseFunc("2026-06-01T10:00:00Z")
	require.NoError(t, err)
	assert.Equal(t, 2026, parsed.Year())
}

func TestStorageWave3_BucketStrategyDefaults_AllTypesAndErrors(t *testing.T) {
	_, reg := newWave3BucketStrategyRegistryForTest(t)

	// Missing strategy_type and chrono without format/granularity both error.
	_, err := reg.convertStrategyToBucketStrategy(map[string]any{})
	require.Error(t, err)
	_, err = reg.convertStrategyToBucketStrategy(map[string]any{objects.FieldKeyStrategyType: StrategyTypeChronological})
	require.Error(t, err)

	// Predefined granularity in format field clears format and sets granularity.
	bs, err := reg.convertStrategyToBucketStrategy(map[string]any{
		objects.FieldKeyStrategyType: StrategyTypeChronological,
		objects.FieldKeyField:        objects.FieldKeyCreatedAt,
		objects.FieldKeyFormat:       GranularityDaily,
	})
	require.NoError(t, err)
	cs, ok := bs.(*ChronoBucketStrategy)
	require.True(t, ok)
	assert.Equal(t, GranularityDaily, cs.Granularity)
	assert.Empty(t, cs.Format)
	_, err = cs.ParseFunc("2026-06-01T10:00:00Z")
	require.NoError(t, err)

	// State, Size, FirstLetter (default field), Composite, and unknown fallback.
	for _, tc := range []struct {
		sType    string
		field    string
		wantName string
	}{
		{StrategyTypeState, "status", "state-status"},
		{StrategyTypeSize, "size", "size-size"},
		{StrategyTypeFirstLetter, "", "first-letter"},
		{StrategyTypeComposite, "", "path-based"},
		{"custom_unknown", "", "path-based"},
	} {
		conv, convErr := reg.convertStrategyToBucketStrategy(map[string]any{
			objects.FieldKeyStrategyType: tc.sType,
			objects.FieldKeyField:        tc.field,
		})
		require.NoError(t, convErr)
		assert.Equal(t, tc.wantName, conv.Name())
	}
}

func TestStorageWave3_BucketStrategyDefaults_MultiStrategyAndEnsureAll(t *testing.T) {
	ctx, reg := newWave3BucketStrategyRegistryForTest(t)

	// Inject two enabled strategies for the same kind into loader cache to exercise composite creation.
	sA := makeWave3BucketStrategyObj("STRAT-A", StrategyTypeState, objects.FieldKeyStatus, "", true, []any{objects.KindGoal})
	sB := makeWave3BucketStrategyObj("STRAT-B", StrategyTypeFirstLetter, "", "", true, []any{objects.KindGoal})
	reg.loader.cache["STRAT-A"] = sA
	reg.loader.cache["STRAT-B"] = sB
	reg.loader.kindIndex[objects.KindGoal] = []string{"STRAT-A", "STRAT-B"}

	comp, err := reg.GetStrategyForKind(ctx, objects.KindGoal)
	require.NoError(t, err)
	assert.IsType(t, &CompositeBucketStrategy{}, comp)

	// Single enabled strategy branch.
	reg.loader.kindIndex[objects.KindMilestone] = []string{"STRAT-A"}
	single, err := reg.GetStrategyForKind(ctx, objects.KindMilestone)
	require.NoError(t, err)
	assert.IsType(t, &StateBucketStrategy{}, single)

	// Invalid strategy in composite triggers conversion error and EnsureAllKindsHaveStrategies error branch.
	reg.loader.cache["STRAT-BAD"] = map[string]any{objects.FieldKeyID: "STRAT-BAD", objects.FieldKeyEnabled: true}
	reg.loader.kindIndex[objects.KindGoal] = []string{"STRAT-A", "STRAT-BAD"}
	_, err = reg.GetStrategyForKind(ctx, objects.KindGoal)
	require.Error(t, err)

	strategyMap, err := reg.EnsureAllKindsHaveStrategies(ctx)
	require.NoError(t, err)
	assert.Equal(t, DefaultStrategyError, strategyMap[objects.KindGoal])
	assert.NotEmpty(t, reg.getCommonSystemKinds())

	// Uninitialized loader with failing provider surfaces loader error in GetStrategyForKind.
	errReg := &DefaultBucketStrategyRegistry{
		loader: NewBucketStrategyLoaderWithProvider(&wave3FailingStrategyProvider{loadAllErr: errors.New("load fail")}),
	}
	_, err = errReg.GetStrategyForKind(ctx, objects.KindGoal)
	require.Error(t, err)
}
