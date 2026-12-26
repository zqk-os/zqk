package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave6SpecRecorderStub struct {
	mu      sync.Mutex
	enabled bool
	err     error
	ops     []string
	done    chan struct{}
}

func (r *wave6SpecRecorderStub) IsEnabled() bool {
	return r.enabled
}

func (r *wave6SpecRecorderStub) Record(operation string, builder observability.Builder) error {
	if _, buildErr := builder.Build(); buildErr != nil {
		return buildErr
	}
	r.mu.Lock()
	r.ops = append(r.ops, operation)
	done := r.done
	err := r.err
	r.mu.Unlock()
	if done != nil {
		select {
		case done <- struct{}{}:
		default:
		}
	}
	return err
}

type wave6TestEnv struct {
	root   string
	fos    *FileObjectStorage
	secCtx *SecurityContext
	ctx    context.Context
}

func newWave6TestEnv(t *testing.T) *wave6TestEnv {
	t.Helper()
	root, fos, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	return &wave6TestEnv{
		root:   root,
		fos:    fos,
		secCtx: secCtx,
		ctx:    context.Background(),
	}
}

func withWave6CacheCheckerCleanup(t *testing.T) {
	t.Helper()
	orig := GetCacheChecker()
	t.Cleanup(func() { SetCacheChecker(orig) })
}

func newWave6TestEnvWithCacheCleanup(t *testing.T) *wave6TestEnv {
	t.Helper()
	env := newWave6TestEnv(t)
	withWave6CacheCheckerCleanup(t)
	return env
}

func waitWave6SpecSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatal("timed out waiting for async spec metric signal")
	}
}

func TestStorageWave6ZeroConfig_OperationsAndQueryScopeKinds(t *testing.T) {
	t.Parallel()

	require.Equal(t, "entry", PersistenceStepEntry.String())
	require.Equal(t, "listing_index_flush", PersistenceStepIndexFlush.String())
	require.Equal(t, "initialize", PersistenceStepInitialize.String())

	require.True(t, IsEphemeralSystemKind("  AUDIT_EVENT "))
	require.True(t, IsEphemeralSystemKind(objects.KindMcpSession))
	require.False(t, IsEphemeralSystemKind(objects.KindGoal))

	ephemeral := EphemeralSystemKinds()
	require.Contains(t, ephemeral, objects.KindAuditEvent)
	require.Contains(t, ephemeral, objects.KindZqkSession)

	hvKinds := SystemCheckIncludedHighVolumeKinds()
	require.Contains(t, hvKinds, objects.KindSchedulerJob)
	hvKinds[0] = "mutated"
	require.NotContains(t, SystemCheckIncludedHighVolumeKinds(), "mutated")

	require.True(t, IsSystemCheckIncludedHighVolumeKind(" SCHEDULER_JOB "))
	require.False(t, IsSystemCheckIncludedHighVolumeKind(objects.KindGoal))
}

func TestStorageWave6ZeroConfig_ExternalTSDBProvider(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	pt := TSDBPoint{
		Measurement: "storage_wave6",
		Tags:        map[string]string{"env": "test"},
		Fields:      map[string]any{"count": 1},
		Timestamp:   time.Now().UTC(),
	}

	for _, kind := range []string{"influxdb", "prometheus", "opentsdb"} {
		prov := NewExternalTSDBProvider(ExternalTSDBConfig{
			Type:     kind,
			Endpoint: "http://127.0.0.1:8086",
			Token:    "tok",
			Org:      "org",
			Bucket:   "bkt",
		})
		require.NoError(t, prov.Initialize(ctx))
		require.NoError(t, prov.WriteBatch(ctx, nil))
		require.NoError(t, prov.WritePoint(ctx, pt))
		res, err := prov.Query(ctx, TSDBQuery{Measurement: "storage_wave6"})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Empty(t, res.Points)
		require.NoError(t, prov.Close(ctx))
	}

	bad := NewExternalTSDBProvider(ExternalTSDBConfig{Type: "unsupported_backend"})
	require.Error(t, bad.Initialize(ctx))
	require.Error(t, bad.WritePoint(ctx, pt))
	require.NoError(t, bad.WriteBatch(ctx, nil))
}

func TestStorageWave6ZeroConfig_SpecMetricsCollectorAndRecorder(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	collector := NewSpecMetricsCollector(nil)
	require.NotNil(t, collector.getSpecMetricsRecorder())

	fieldData, err := buildSpecFieldOperationMetric("goal", "title", "remove", true, 5*time.Millisecond, false).Build()
	require.NoError(t, err)
	require.False(t, fieldData.Success)
	require.Contains(t, fieldData.Tags, ConstMiscBreakingChange)

	changeData, err := buildSpecChangeMetric("goal", "update", 3, 1, 2*time.Millisecond).Build()
	require.NoError(t, err)
	require.Contains(t, changeData.Tags, ConstMiscBreakingChanges)

	detData, err := buildSpecBreakingChangeDetectionMetric("goal", "status", []string{"enum removed"}).Build()
	require.NoError(t, err)
	require.Equal(t, 1, detData.Fields["reason_count"])

	okStub := &wave6SpecRecorderStub{enabled: true, done: make(chan struct{}, 3)}
	collector.recorder = okStub
	collector.RecordFieldOperation(ctx, "goal", "title", "add", false, time.Millisecond, true)
	collector.RecordSpecChange(ctx, "goal", "update", 2, 0, time.Millisecond)
	collector.RecordBreakingChangeDetection(ctx, "goal", "title", []string{"type changed"})
	for range 3 {
		waitWave6SpecSignal(t, okStub.done)
	}

	errStub := &wave6SpecRecorderStub{enabled: true, err: errors.New("recorder failed"), done: make(chan struct{}, 3)}
	collector.recorder = errStub
	collector.RecordFieldOperation(ctx, "goal", "title", "remove", true, time.Millisecond, false)
	collector.RecordSpecChange(ctx, "goal", "delete", 1, 1, time.Millisecond)
	collector.RecordBreakingChangeDetection(ctx, "goal", "status", []string{"required added"})
	for range 3 {
		waitWave6SpecSignal(t, errStub.done)
	}
}

func TestStorageWave6ZeroConfig_SystemCheckWrapper(t *testing.T) {
	ctx := context.Background()
	var nilStore *FileObjectStorage
	_, err := nilStore.RunSystemCheckForHandCASAndDupIDs(ctx)
	require.Error(t, err)

	env := newWave6TestEnv(t)
	kindDir := env.fos.GetKindDir(objects.KindGoal)
	require.NoError(t, fileutil.EnsureDir(kindDir))

	dupA := filepath.Join(kindDir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.yaml")
	dupB := filepath.Join(kindDir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.yaml")
	payload := []byte("id: GOAL-DUP-WAVE6\nkind: goal\n")
	require.NoError(t, fileutil.WriteFile(dupA, payload, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(dupB, payload, paths.FilePerm644))

	results, err := env.fos.RunSystemCheckForHandCASAndDupIDs(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, results)
}

func TestStorageWave6ZeroConfig_StorageConfigAndProjectRootCopy(t *testing.T) {
	orig := GetStorageConfig()
	t.Cleanup(func() { SetStorageConfig(orig) })

	def := DefaultStorageConfig()
	require.Equal(t, ".yaml", def.YAMLExtension)
	require.Equal(t, ".yml", def.YAMLAltExtension)

	SetStorageConfig(nil)
	require.Equal(t, orig, GetStorageConfig())

	custom := DefaultStorageConfig()
	custom.YAMLExtension = ".custom.yaml"
	SetStorageConfig(custom)
	require.Equal(t, ".custom.yaml", GetStorageConfig().YAMLExtension)

	modRoot := moduleRootFromGoEnv(t)
	require.NotEmpty(t, modRoot)
	require.Equal(t, modRoot, moduleRootFromGoEnvTB(t))
	require.Equal(t, modRoot, projectRootForSpecCopy(t))
	require.Equal(t, modRoot, ProjectRootForSpecCopyForTest(t))
}

func TestStorageWave6ZeroConfig_RemoveEmptyBucketDirectories(t *testing.T) {
	env := newWave6TestEnv(t)
	fos := env.fos

	removed, err := fos.RemoveEmptyBucketDirectories("unknown_wave6_kind")
	require.NoError(t, err)
	require.Equal(t, 0, removed)

	kindDir := fos.GetKindDir(objects.KindAuditEvent)
	require.NoError(t, fileutil.RemoveAll(kindDir))
	removed, err = fos.RemoveEmptyBucketDirectories(objects.KindAuditEvent)
	require.NoError(t, err)
	require.Equal(t, 0, removed)

	require.NoError(t, fileutil.WriteFile(kindDir, []byte("not-a-dir"), paths.FilePerm644))
	_, err = fos.RemoveEmptyBucketDirectories(objects.KindAuditEvent)
	require.Error(t, err)
	require.NoError(t, fileutil.Remove(kindDir))

	require.NoError(t, fileutil.EnsureDir(kindDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(kindDir, "note.txt"), []byte("top"), paths.FilePerm644))
	yamlBucket := filepath.Join(kindDir, "2026-01")
	ymlBucket := filepath.Join(kindDir, "2026-02")
	emptyBucket := filepath.Join(kindDir, "2026-03")
	require.NoError(t, fileutil.EnsureDir(yamlBucket))
	require.NoError(t, fileutil.EnsureDir(ymlBucket))
	require.NoError(t, fileutil.EnsureDir(emptyBucket))
	require.NoError(t, fileutil.WriteFile(filepath.Join(yamlBucket, "a.yaml"), []byte("id: A\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(ymlBucket, "b.yml"), []byte("id: B\n"), paths.FilePerm644))

	removed, err = fos.RemoveEmptyBucketDirectories(objects.KindAuditEvent)
	require.NoError(t, err)
	require.Equal(t, 1, removed)

	nestedBucket := filepath.Join(kindDir, "2026-04")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(nestedBucket, "child")))
	_, err = fos.RemoveEmptyBucketDirectories(objects.KindAuditEvent)
	require.Error(t, err)

	require.False(t, isEmptyBucketDir(filepath.Join(kindDir, "does-not-exist")))
}

func TestStorageWave6ZeroConfig_SemanticCompressionConfig(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.Equal(t, "zlib", GetDefaultCompressionPolicyForKind("graph_node").Algorithm)
	require.Equal(t, "zlib", GetDefaultCompressionPolicyForKind(objects.KindAuditEvent).Algorithm)
	require.Equal(t, "zlib", GetDefaultCompressionPolicyForKind(objects.KindSchedulerJob).Algorithm)
	require.Equal(t, "none", GetDefaultCompressionPolicyForKind(objects.KindGoal).Algorithm)

	require.Equal(t, "none", GetCompressionPolicy(tmpDir, objects.KindGoal).Algorithm)
	emptyReg := GetFieldRegistry(tmpDir)
	require.NotNil(t, emptyReg)
	origObj := map[string]any{"title": "hello"}
	require.Equal(t, origObj, emptyReg.TranslateFieldKeys(origObj))
	require.Equal(t, origObj, emptyReg.RestoreFieldKeys(origObj))
	var nilReg *FieldRegistry
	require.Equal(t, origObj, nilReg.TranslateFieldKeys(origObj))
	require.Equal(t, origObj, nilReg.RestoreFieldKeys(origObj))

	polDir := filepath.Join(tmpDir, paths.ProcessDir, ConstMiscCompressionPolicy)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polDir, "ignored_sub")))
	require.NoError(t, fileutil.WriteFile(filepath.Join(polDir, "readme.txt"), []byte("ignore"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(polDir, "bad.yaml"), []byte(":::bad"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(polDir, "goal.yaml"), []byte("target_kind: goal\nalgorithm: zstd\nthreshold_bytes: 256\n"), paths.FilePerm644))

	loadedPol := GetCompressionPolicy(tmpDir, objects.KindGoal)
	require.Equal(t, "zstd", loadedPol.Algorithm)
	require.Equal(t, 256, loadedPol.ThresholdBytes)

	regDir := filepath.Join(tmpDir, paths.ProcessDir, ConstMiscFieldRegistry)
	require.NoError(t, fileutil.EnsureDir(regDir))
	regYAML := "active_fields:\n  - \"title:0x01\"\n  - \"status:2\"\n  - \"bad:notnum\"\n  - \"nocolon\"\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(regDir, "reg.yaml"), []byte(regYAML), paths.FilePerm644))

	reg := GetFieldRegistry(tmpDir)
	translated := reg.TranslateFieldKeys(map[string]any{"title": "T", "status": "open", "other": 7})
	require.Equal(t, "T", translated[string([]byte{0x00, 0x01})])
	require.Equal(t, "open", translated[string([]byte{0x00, 0x02})])
	require.Equal(t, 7, translated["other"])

	translated[string([]byte{0x00, 0xfe})] = "unknown-byte-key"
	restored := reg.RestoreFieldKeys(translated)
	require.Equal(t, "T", restored["title"])
	require.Equal(t, "open", restored["status"])
	require.Equal(t, 7, restored["other"])
	require.Equal(t, "unknown-byte-key", restored[string([]byte{0x00, 0xfe})])
}

func TestStorageWave6ZeroConfig_WorkEnvelopeBackfill(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	nilRes := BackfillWorkEnvelopeCompletedAt(ctx, secCtx, nil, true, 0)
	require.NotEmpty(t, nilRes.Errors)

	kinds := effortAwareKindNames()
	require.Contains(t, kinds, objects.KindBacklogItem)
	targetKind := objects.KindBacklogItem
	doneStatus := objects.ObjectStatusComplete
	var errKind, nilListKind string
	for _, k := range kinds {
		if k == targetKind {
			continue
		}
		if errKind == "" {
			errKind = k
		} else if nilListKind == "" {
			nilListKind = k
			break
		}
	}

	makeObj := func(id, status, updatedAt, completedAt string) map[string]any {
		return map[string]any{
			objects.FieldKeyID:          id,
			objects.FieldKeyKind:        targetKind,
			objects.FieldKeyStatus:      status,
			objects.FieldKeyUpdatedAt:   updatedAt,
			objects.FieldKeyCompletedAt: completedAt,
		}
	}

	stub := &metricStubStorage{
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
			switch f.Kind {
			case errKind:
				return nil, errors.New("list failure")
			case nilListKind:
				return nil, nil
			case targetKind:
				return &QueryResult{Objects: []map[string]any{
					makeObj("", doneStatus, "2026-01-01T00:00:00Z", ""),
					makeObj("OBJ-INPROG", "in_progress", "2026-01-01T00:00:00Z", ""),
					makeObj("OBJ-OK-1", doneStatus, "2026-01-02T03:04:05Z", ""),
					makeObj("OBJ-FAIL-2", doneStatus, "2026-01-03T03:04:05Z", ""),
				}}, nil
			default:
				return &QueryResult{}, nil
			}
		},
		updateFn: func(_ context.Context, _ *SecurityContext, id string, _ map[string]any) error {
			if id == "OBJ-FAIL-2" {
				return errors.New("update denied")
			}
			return nil
		},
	}

	dryRes := BackfillWorkEnvelopeCompletedAt(ctx, secCtx, stub, true, 1)
	require.True(t, dryRes.DryRun)
	require.Equal(t, 1, dryRes.Planned)
	require.Equal(t, 0, dryRes.Applied)

	applyRes := BackfillWorkEnvelopeCompletedAt(ctx, secCtx, stub, false, 0)
	require.False(t, applyRes.DryRun)
	require.Equal(t, 2, applyRes.Planned)
	require.Equal(t, 1, applyRes.Applied)
	require.NotEmpty(t, applyRes.Errors)
}

func TestStorageWave6ZeroConfig_UpdateNonCASIDChange_HappyAndBoundaries(t *testing.T) {
	env := newWave6TestEnvWithCacheCleanup(t)
	fos, secCtx, ctx := env.fos, env.secCtx, env.ctx
	origHandler := GetCacheOperationHandler()
	t.Cleanup(func() { SetCacheOperationHandler(origHandler) })

	kind := "maturation_report"
	kindDir := fos.GetKindDir(kind)
	require.NoError(t, fileutil.EnsureDir(kindDir))

	err := fos.updateNonCASPathIDChange(ctx, secCtx, "unknown_kind_w6", "OLD-1", "NEW-1", "", map[string]any{}, map[string]any{})
	require.Error(t, err)

	oldPath := filepath.Join(kindDir, "MAT-W6-OLD.yaml")
	newPath := filepath.Join(kindDir, "MAT-W6-NEW.yaml")
	require.NoError(t, fileutil.WriteFile(oldPath, []byte("id: MAT-W6-OLD\nkind: maturation_report\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(newPath, []byte("id: MAT-W6-NEW\nkind: maturation_report\n"), paths.FilePerm644))
	oldHR := fos.newHashRegistry(ctx, kind, kindDir)
	oldHR.SetHash(filepath.Base(oldPath), "deadbeef")
	require.NoError(t, fos.saveHashRegistry(oldHR))

	SetCacheChecker(func(id string) (string, bool) {
		if id == "MAT-W6-NEW" {
			return newPath, true
		}
		if id == "MAT-W6-DIR" {
			return kindDir, true
		}
		return "", false
	})
	SetCacheOperationHandler(func(_ *pkgctx.CacheContext) error {
		return errors.New("cache handler warn")
	})

	cacheCtx := pkgctx.WithCacheIDChange(ctx, "MAT-W6-OLD", "MAT-W6-NEW", kind, newPath)
	existing := map[string]any{objects.FieldKeyID: "MAT-W6-NEW", objects.FieldKeyKind: kind, objects.FieldKeyTitle: "Renamed"}
	require.NoError(t, fos.updateNonCASPathIDChange(cacheCtx, secCtx, kind, "MAT-W6-OLD", "MAT-W6-NEW", oldPath, existing, map[string]any{}))

	require.NoError(t, fos.updateNonCASPathIDChange(ctx, secCtx, kind, "MAT-W6-GONE", "MAT-W6-NEW", filepath.Join(kindDir, "missing-old.yaml"), existing, map[string]any{}))

	err = fos.updateNonCASPathIDChange(ctx, secCtx, kind, "MAT-W6-OLD", "MAT-W6-DIR", oldPath, existing, map[string]any{})
	require.Error(t, err)
}

func TestStorageWave6ZeroConfig_UpdateNonCASIDChange_HashRegistryErrors(t *testing.T) {
	env := newWave6TestEnvWithCacheCleanup(t)
	fos, secCtx, ctx := env.fos, env.secCtx, env.ctx

	kind := objects.KindGoal
	kindDir := fos.GetKindDir(kind)
	require.NoError(t, fileutil.EnsureDir(kindDir))

	hashFile := filepath.Join(kindDir, ".goal.hashes")
	require.NoError(t, fileutil.WriteFile(hashFile, []byte("not-valid-json"), paths.FilePerm644))
	newPath := filepath.Join(kindDir, "GOAL-W6-ERR.yaml")
	require.NoError(t, fileutil.WriteFile(newPath, []byte("id: GOAL-W6-ERR\n"), paths.FilePerm644))

	SetCacheChecker(func(id string) (string, bool) {
		if id == "GOAL-W6-ERR" {
			return newPath, true
		}
		return "", false
	})

	hr := fos.newHashRegistry(ctx, kind, kindDir)
	require.NoError(t, hr.InitiateShutdown())

	existing := map[string]any{objects.FieldKeyID: "GOAL-W6-ERR", objects.FieldKeyKind: kind, objects.FieldKeyTitle: "Fail Save"}
	err := fos.updateNonCASPathIDChange(ctx, secCtx, kind, "GOAL-W6-OLD", "GOAL-W6-ERR", filepath.Join(kindDir, "old.yaml"), existing, map[string]any{})
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "GOAL-W6-OLD"))
}
