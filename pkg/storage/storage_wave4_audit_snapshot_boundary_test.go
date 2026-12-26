package storage

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave4TSDBSink struct {
	mu     sync.Mutex
	points []TSDBPoint
	err    error
}

func (s *wave4TSDBSink) Initialize(context.Context) error { return nil }
func (s *wave4TSDBSink) WritePoint(_ context.Context, pt TSDBPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.points = append(s.points, pt)
	return s.err
}
func (s *wave4TSDBSink) WriteBatch(context.Context, []TSDBPoint) error { return nil }
func (s *wave4TSDBSink) Query(context.Context, TSDBQuery) (*TSDBQueryResult, error) {
	return &TSDBQueryResult{}, nil
}
func (s *wave4TSDBSink) Close(context.Context) error { return nil }

type wave4MetricStorage struct {
	ObjectStorageProvider
	createFn func(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error
}

func (w *wave4MetricStorage) Create(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error {
	if w.createFn != nil {
		return w.createFn(ctx, secCtx, obj)
	}
	return nil
}

func newWave4AuditGroup(key, eventType, targetKind string, count int) *AggregationGroup {
	now := time.Now().UTC()
	return &AggregationGroup{
		Key:        key,
		EventType:  eventType,
		TargetKind: targetKind,
		Count:      count,
		FirstSeen:  now.Add(-time.Minute),
		LastSeen:   now,
	}
}

func newWave4TestFileStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})
	return tmpDir, fos
}

func newWave4TestAuditBuffer(t *testing.T, root string, window time.Duration, sink *wave4TSDBSink) *AuditEventBuffer {
	t.Helper()
	buf := NewAuditEventBufferWithConfig(root, pkgctx.NewSystemSecurityContext(), DefaultAggregationRules(), window, 10, true)
	t.Cleanup(func() { require.NoError(t, buf.Shutdown()) })
	if sink != nil {
		buf.mu.Lock()
		buf.tsdb = sink
		buf.mu.Unlock()
	}
	return buf
}

func TestStorageWave4_AuditEventBufferFlush_FlushAndGroupPaths(t *testing.T) {
	tmpDir, fos := newWave4TestFileStorage(t)

	prevCB := getAuditBufferFlushEventCallback()
	t.Cleanup(func() { SetAuditBufferFlushEventCallback(prevCB) })

	var mu sync.Mutex
	var statuses []string
	SetAuditBufferFlushEventCallback(func(_ context.Context, _ string, _ ObjectStorageProvider, _, _, status, _, _, _ string, _ int, _ string, _ time.Duration, _ error) {
		mu.Lock()
		statuses = append(statuses, status)
		mu.Unlock()
	})

	sink := &wave4TSDBSink{}
	buf := newWave4TestAuditBuffer(t, tmpDir, time.Hour, sink)
	buf.SetFileStorage(fos)

	require.NoError(t, buf.Flush())

	buf.mu.Lock()
	buf.buffer["k-empty"] = newWave4AuditGroup("k-empty", "object_read", objects.KindGoal, 0)
	buf.buffer["k-ok"] = newWave4AuditGroup("k-ok", "object_read", objects.KindGoal, 3)
	buf.mu.Unlock()
	require.NoError(t, buf.Flush())

	sink.mu.Lock()
	assert.Len(t, sink.points, 1)
	sink.mu.Unlock()

	sink.err = errors.New("tsdb down")
	buf.mu.Lock()
	buf.buffer["k-err"] = newWave4AuditGroup("k-err", "object_read", objects.KindGoal, 2)
	buf.mu.Unlock()
	require.NoError(t, buf.Flush())

	mu.Lock()
	assert.Contains(t, statuses, StatusStart)
	assert.Contains(t, statuses, StatusComplete)
	assert.Contains(t, statuses, StatusError)
	mu.Unlock()
}

func TestStorageWave4_AuditEventBufferFlush_FlushGroupCallbacksAndChannels(t *testing.T) {
	sink := &wave4TSDBSink{}
	buf := newWave4TestAuditBuffer(t, t.TempDir(), time.Hour, sink)

	var cbKeys []string
	var cbErrs []error
	buf.SetFlushErrorCallback(func(key string, err error) {
		cbKeys = append(cbKeys, key)
		cbErrs = append(cbErrs, err)
	})
	prog := make(chan FlushProgress, 2)
	buf.SetFlushProgressChannel(prog)

	// Missing key returns early without invoking callback.
	buf.flushGroup("missing-key")
	assert.Empty(t, cbKeys)

	// Success with room in progress channel.
	buf.mu.Lock()
	buf.buffer["g-ok"] = newWave4AuditGroup("g-ok", "object_read", objects.KindGoal, 2)
	buf.mu.Unlock()
	buf.flushGroup("g-ok")
	gotOK := <-prog
	assert.Equal(t, StatusSuccess, gotOK.Status)

	// Error with room in progress channel.
	sink.err = errors.New("sink failure")
	buf.mu.Lock()
	buf.buffer["g-err"] = newWave4AuditGroup("g-err", "object_read", objects.KindGoal, 1)
	buf.mu.Unlock()
	buf.flushGroup("g-err")
	gotErr := <-prog
	assert.Equal(t, StatusError, gotErr.Status)
	assert.Error(t, gotErr.Error)

	// Full unbuffered channel exercises non-blocking drop default branches (success and error).
	buf.SetFlushProgressChannel(make(chan FlushProgress))
	buf.mu.Lock()
	buf.buffer["g-drop-err"] = newWave4AuditGroup("g-drop-err", "object_read", objects.KindGoal, 1)
	buf.mu.Unlock()
	buf.flushGroup("g-drop-err")

	sink.err = nil
	buf.mu.Lock()
	buf.buffer["g-drop-ok"] = newWave4AuditGroup("g-drop-ok", "object_read", objects.KindGoal, 1)
	buf.mu.Unlock()
	buf.flushGroup("g-drop-ok")

	assert.Equal(t, []string{"g-ok", "g-err", "g-drop-err", "g-drop-ok"}, cbKeys)
	assert.Len(t, cbErrs, 4)
}

func TestStorageWave4_AuditEventBufferFlush_PeriodicAndMkdirError(t *testing.T) {
	tmpDir, fos := newWave4TestFileStorage(t)
	blockedRoot := filepath.Join(tmpDir, "root-file")
	require.NoError(t, fileutil.WriteFile(blockedRoot, []byte("not-a-dir"), paths.FilePerm644))

	bufErr := newWave4TestAuditBuffer(t, blockedRoot, time.Hour, nil)
	err := bufErr.flushExtractedGroup(context.Background(), "k-bad", newWave4AuditGroup("k-bad", "object_read", objects.KindGoal, 1))
	require.Error(t, err)

	// Periodic flush tick with async audit events disabled vs enabled, plus stopChan exit.
	t.Setenv(metricsrecording.AsyncAuditMetricsEventsEnv(), "0")
	bufDisabled := NewAuditEventBufferWithConfig(tmpDir, pkgctx.NewSystemSecurityContext(), DefaultAggregationRules(), 5*time.Millisecond, 10, true)
	require.NoError(t, bufDisabled.Shutdown())

	t.Setenv(metricsrecording.AsyncAuditMetricsEventsEnv(), "1")
	flushedCh := make(chan struct{}, 4)
	sink := &wave4TSDBSink{}
	prevCB := getAuditBufferFlushEventCallback()
	t.Cleanup(func() { SetAuditBufferFlushEventCallback(prevCB) })
	SetAuditBufferFlushEventCallback(func(_ context.Context, _ string, _ ObjectStorageProvider, _, _, status, _, _, _ string, _ int, _ string, _ time.Duration, _ error) {
		if status == StatusComplete {
			select {
			case flushedCh <- struct{}{}:
			default:
			}
		}
	})

	bufTick := newWave4TestAuditBuffer(t, tmpDir, 5*time.Millisecond, sink)
	bufTick.SetFileStorage(fos)
	bufTick.mu.Lock()
	bufTick.buffer["k-tick"] = newWave4AuditGroup("k-tick", "object_read", objects.KindGoal, 1)
	bufTick.mu.Unlock()

	select {
	case <-flushedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for periodic flush tick")
	}
}

func TestStorageWave4_AuditEvents_WriteSystemObjectAndHelpers(t *testing.T) {
	tmpDir, fos := newWave4TestFileStorage(t)

	// Empty data error.
	err := WriteSystemObjectAndRegisterHash(filepath.Join(tmpDir, "empty.yaml"), nil, objects.KindGoal, tmpDir, "GOL-EMPTY", nil)
	require.Error(t, err)

	// Stream-backed kind rejected when enabled.
	if StreamStorageEnabledForKind(objects.KindAuditEvent) {
		err = WriteSystemObjectAndRegisterHash(filepath.Join(tmpDir, "a.yaml"), []byte("id: AUD-1\n"), objects.KindAuditEvent, tmpDir, "AUD-1", fos)
		require.Error(t, err)
	}

	// Direct non-CAS write with nil fileStorage, invalid YAML (exercises Unmarshal error in reverse-ref helper).
	nonCASKind := "custom_non_cas_wave4"
	kindDir := filepath.Join(tmpDir, "custom_non_cas")
	filePath := filepath.Join(kindDir, "OBJ-1.yaml")
	require.NoError(t, WriteSystemObjectAndRegisterHash(filePath, []byte(":::bad-yaml:::\n\t["), nonCASKind, kindDir, "OBJ-1", nil))

	// Unknown kind with fileStorage routes through writeSystemObjectViaCAS and surfaces CAS lookup error.
	filePath2 := filepath.Join(kindDir, "OBJ-2.yaml")
	require.Error(t, WriteSystemObjectAndRegisterHash(filePath2, []byte("id: OBJ-2\nkind: custom_non_cas_wave4\n"), nonCASKind, kindDir, "OBJ-2", fos))

	// MkdirAll error when parent path is an existing file.
	blocker := filepath.Join(tmpDir, "file-blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	err = WriteSystemObjectAndRegisterHash(filepath.Join(blocker, "sub", "OBJ-3.yaml"), []byte("id: OBJ-3\n"), nonCASKind, blocker, "OBJ-3", nil)
	require.Error(t, err)

	// OpenFile error when target path is an existing directory.
	dirTarget := filepath.Join(kindDir, "existing_dir")
	require.NoError(t, fileutil.MkdirAll(dirTarget, paths.DirPerm755))
	err = WriteSystemObjectAndRegisterHash(dirTarget, []byte("id: OBJ-4\n"), nonCASKind, kindDir, "OBJ-4", nil)
	require.Error(t, err)

	// Nil registry save retry helper and CLI context helpers.
	require.NoError(t, saveHashRegistryWithRetryForSystemObject(nil, "OBJ-1", "OBJ-1.yaml", "hash"))
	cliCtx := WithCLIOperation(context.Background())
	assert.True(t, IsCLIOperation(cliCtx, nil))
}

func TestStorageWave4_AuditEvents_WriteSystemObjectViaCAS(t *testing.T) {
	tmpDir, fos := newWave4TestFileStorage(t)

	kind := objects.KindGoal
	kindDir := filepath.Join(tmpDir, paths.ProcessDir, objects.GetDirectoryFromKind(kind))
	require.NoError(t, fileutil.EnsureDir(kindDir))

	// Flat CAS path (bucketDir == "").
	flatPath := filepath.Join(kindDir, "GOL-CAS-FLAT.yaml")
	data1 := []byte("id: GOL-CAS-FLAT\nkind: goal\ntitle: Flat CAS\n")
	require.NoError(t, WriteSystemObjectAndRegisterHash(flatPath, data1, kind, kindDir, "GOL-CAS-FLAT", fos))

	// Bucketed CAS path (fileDir != kindDir && HasPrefix(fileDir, kindDir)).
	bucketDir := filepath.Join(kindDir, "2026-03")
	require.NoError(t, fileutil.EnsureDir(bucketDir))
	bucketPath := filepath.Join(bucketDir, "GOL-CAS-BUCKET.yaml")
	data2 := []byte("id: GOL-CAS-BUCKET\nkind: goal\ntitle: Bucket CAS\n")
	require.NoError(t, WriteSystemObjectAndRegisterHash(bucketPath, data2, kind, kindDir, "GOL-CAS-BUCKET", fos))

	// Empty payload hits cas.Create error path (flat and bucketed).
	err := writeSystemObjectViaCAS(flatPath, nil, kind, kindDir, "GOL-CAS-EMPTY", fos)
	require.Error(t, err)
	err = writeSystemObjectViaCAS(bucketPath, nil, kind, kindDir, "GOL-CAS-BUCKET-EMPTY", fos)
	require.Error(t, err)
}

func TestStorageWave4_AuditIdentityMetadata_AllFieldsAndEmpty(t *testing.T) {
	t.Setenv(zqkenv.AgentID().Name(), "agent-wave4")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.ParentSessionID().Name(), "")

	ctx := pkgctx.WithHostSessionID(context.Background(), "host-session-wave4")
	ctx = pkgctx.WithParentSessionID(ctx, "parent-session-wave4")
	secCtx := &pkgctx.SecurityContext{
		AccountID: "ACC-WAVE4",
		Roles:     []string{"engineer", "auditor"},
		PersonaID: "PER-WAVE4",
	}
	meta := make(map[string]any)
	rec := applyAuditIdentityMetadata(ctx, secCtx, meta)
	assert.Equal(t, "ACC-WAVE4", rec.AccountID)
	assert.Equal(t, "ACC-WAVE4", meta[objects.FieldKeyAccountID])
	assert.Equal(t, []string{"engineer", "auditor"}, meta[objects.FieldKeyRoles])
	assert.Equal(t, "PER-WAVE4", meta[objects.FieldKeyPersonaID])
	assert.Equal(t, "agent-wave4", meta[objects.FieldKeyAgentID])
	assert.Equal(t, "host-session-wave4", meta[objects.FieldKeyHostSessionID])
	assert.Equal(t, "parent-session-wave4", meta[objects.FieldKeyParentSessionID])

	t.Setenv(zqkenv.AgentID().Name(), "")
	emptyMeta := make(map[string]any)
	emptyRec := applyAuditIdentityMetadata(context.Background(), nil, emptyMeta)
	assert.NotEmpty(t, emptyRec.AccountID)
	assert.Equal(t, emptyRec.AccountID, emptyMeta[objects.FieldKeyAccountID])
	assert.NotContains(t, emptyMeta, objects.FieldKeyRoles)
}

func TestStorageWave4_AuditMetricsCollect_BranchesAndReset(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	wStart := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	wEnd := wStart.Add(time.Hour)

	// Disabled metrics recording returns empty without error.
	t.Setenv(zqkenv.TestMetricsRecording().Name(), "0")
	disabledCollector := NewAuditMetricsCollector(nil)
	id, err := disabledCollector.CollectMetrics(ctx, secCtx, wStart, wEnd)
	require.NoError(t, err)
	assert.Empty(t, id)

	// Enable metrics recording for remaining branches.
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)

	// Nil storage returns ErrMsgStorageNotConfigured.
	nilCollector := NewAuditMetricsCollector(nil)
	_, err = nilCollector.CollectMetrics(ctx, secCtx, wStart, wEnd)
	require.Error(t, err)

	// Storage Create returns error.
	errCollector := NewAuditMetricsCollector(&wave4MetricStorage{
		createFn: func(_ context.Context, _ *SecurityContext, _ map[string]any) error {
			return errors.New("create metric boom")
		},
	})
	_, err = errCollector.CollectMetrics(ctx, secCtx, wStart, wEnd)
	require.Error(t, err)

	// Storage Create removes ID -> ErrMsgMetricIDNotSet.
	noIDCollector := NewAuditMetricsCollector(&wave4MetricStorage{
		createFn: func(_ context.Context, _ *SecurityContext, obj map[string]any) error {
			delete(obj, objects.FieldKeyID)
			return nil
		},
	})
	_, err = noIDCollector.CollectMetrics(ctx, secCtx, wStart, wEnd)
	require.Error(t, err)

	// Happy path CollectAndReset verifies ID returned and counters reset.
	okCollector := NewAuditMetricsCollector(&wave4MetricStorage{})
	okCollector.RecordAuditEventCreation(ctx, "object_created", true, 5*time.Millisecond, true)
	okCollector.RecordAuditEventValidation(false)
	okCollector.RecordAuditEventDuplicate()
	okCollector.RecordAuditEventMerged()
	gotID, err := okCollector.CollectAndReset(ctx, secCtx, wStart, wEnd)
	require.NoError(t, err)
	assert.NotEmpty(t, gotID)
	snap := okCollector.GetSnapshot()
	assert.Zero(t, snap.EventsCreated)
	assert.Zero(t, snap.EventsValidated)
	assert.Zero(t, snap.EventsDuplicated)
	assert.Zero(t, snap.EventsMerged)
}

func TestStorageWave4_AuditStreamMigrate_EdgeAndSuccessCases(t *testing.T) {
	// Empty projectRoot is a no-op.
	moved, updated, err := MigrateAuditStreamToCanonicalLocation("")
	require.NoError(t, err)
	assert.Equal(t, 0, moved)
	assert.False(t, updated)

	// Missing legacy dir is a no-op.
	emptyRoot := t.TempDir()
	moved, updated, err = MigrateAuditStreamToCanonicalLocation(emptyRoot)
	require.NoError(t, err)
	assert.Equal(t, 0, moved)
	assert.False(t, updated)

	// Legacy dir path is a file -> ReadDir error.
	badLegacyRoot := t.TempDir()
	zqkDir := filepath.Join(badLegacyRoot, paths.ProjectDataDir)
	require.NoError(t, fileutil.EnsureDir(zqkDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(zqkDir, paths.AuditStreamsDir), []byte("file"), paths.FilePerm644))
	_, _, err = MigrateAuditStreamToCanonicalLocation(badLegacyRoot)
	require.Error(t, err)

	// Legacy dir has only ignored entries (subdir, non-matching name, short date) -> 0 moved.
	skipRoot := t.TempDir()
	skipLegacy := filepath.Join(skipRoot, paths.ProjectDataDir, paths.AuditStreamsDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skipLegacy, "nested-dir")))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skipLegacy, "readme.txt"), []byte("x"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skipLegacy, "audit_stream_2026-3-3.jsonl"), []byte("x"), paths.FilePerm644))
	moved, updated, err = MigrateAuditStreamToCanonicalLocation(skipRoot)
	require.NoError(t, err)
	assert.Equal(t, 0, moved)
	assert.False(t, updated)

	// Canonical dir blocked by regular file -> EnsureDir error.
	blockedRoot := t.TempDir()
	blockedLegacy := filepath.Join(blockedRoot, paths.ProjectDataDir, paths.AuditStreamsDir)
	require.NoError(t, fileutil.EnsureDir(blockedLegacy))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedLegacy, "audit_stream_2026-03-03.jsonl"), []byte("{}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir, paths.StreamsDir), []byte("blocker"), paths.FilePerm644))
	_, _, err = MigrateAuditStreamToCanonicalLocation(blockedRoot)
	require.Error(t, err)
}

func TestStorageWave4_AuditStreamMigrate_RegistryRewriteAndCopyFallback(t *testing.T) {
	root := t.TempDir()
	legacyDir := filepath.Join(root, paths.ProjectDataDir, paths.AuditStreamsDir)
	require.NoError(t, fileutil.EnsureDir(legacyDir))
	legacyFile := filepath.Join(legacyDir, "audit_stream_2026-03-03.jsonl")
	require.NoError(t, fileutil.WriteFile(legacyFile, []byte(`{"id":"AUD-1"}`+"\n"), paths.FilePerm644))

	regPath := streamRegistryPath(root, auditEventKind)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(regPath)))
	regContent := "" +
		"\n" +
		"not-json-line\n" +
		`{"id":"AUD-NOLOC"}` + "\n" +
		`{"id":"AUD-BADLOC","loc":"no-offset-here"}` + "\n" +
		`{"id":"AUD-OTHER","loc":"/other/path.jsonl` + SeparatorPathOffset + `42"}` + "\n" +
		`{"id":"AUD-1","loc":"` + legacyFile + SeparatorPathOffset + `0"}` + "\n"
	require.NoError(t, fileutil.WriteFile(regPath, []byte(regContent), paths.FilePerm600))

	moved, updated, err := MigrateAuditStreamToCanonicalLocation(root)
	require.NoError(t, err)
	assert.Equal(t, 1, moved)
	assert.True(t, updated)

	// Rewriting when no path matches leaves registry unchanged and removes temp file.
	changed, err := rewriteStreamRegistryPaths(regPath, map[string]string{"/never/matches": "/dest"})
	require.NoError(t, err)
	assert.False(t, changed)

	// Missing registry file is a no-op; directory registry path errors during scan and migration.
	changed, err = rewriteStreamRegistryPaths(filepath.Join(root, "missing-registry.jsonl"), map[string]string{"a": "b"})
	require.NoError(t, err)
	assert.False(t, changed)
	badRegRoot := t.TempDir()
	badLeg := filepath.Join(badRegRoot, paths.ProjectDataDir, paths.AuditStreamsDir)
	require.NoError(t, fileutil.EnsureDir(badLeg))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badLeg, "audit_stream_2026-03-05.jsonl"), []byte("{}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.EnsureDir(streamRegistryPath(badRegRoot, auditEventKind)))
	_, _, err = MigrateAuditStreamToCanonicalLocation(badRegRoot)
	require.Error(t, err)

	// copyFile success and missing-source error; splitLocPathOffset negative case.
	src := filepath.Join(root, "copy-src.txt")
	dst := filepath.Join(root, "copy-dst.txt")
	require.NoError(t, fileutil.WriteFile(src, []byte("payload"), paths.FilePerm600))
	require.NoError(t, copyFile(src, dst))
	require.Error(t, copyFile(filepath.Join(root, "does-not-exist"), dst))

	_, _, ok := splitLocPathOffset("missing-colon")
	assert.False(t, ok)

	// Rename + copy fallback error when canonicalPath is a non-empty directory.
	fallbackRoot := t.TempDir()
	fbLegacy := filepath.Join(fallbackRoot, paths.ProjectDataDir, paths.AuditStreamsDir)
	fbCanon := filepath.Join(fallbackRoot, paths.ProjectDataDir, paths.StreamsDir, auditEventKind, "2026-03-04"+streamFileSuffix)
	require.NoError(t, fileutil.EnsureDir(fbLegacy))
	require.NoError(t, fileutil.EnsureDir(fbCanon))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fbCanon, "occupant"), []byte("x"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fbLegacy, "audit_stream_2026-03-04.jsonl"), []byte("{}\n"), paths.FilePerm644))
	_, _, err = MigrateAuditStreamToCanonicalLocation(fallbackRoot)
	require.Error(t, err)
}

func TestStorageWave4_CommitDeadline_AllPaths(t *testing.T) {
	// checkPreCommitContext: nil, active, canceled, deadline exceeded.
	require.NoError(t, checkPreCommitContext(nil)) //nolint:staticcheck // intentionally testing nil context guard
	require.NoError(t, checkPreCommitContext(context.Background()))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err := checkPreCommitContext(canceledCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cancelled before commit")

	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()
	err = checkPreCommitContext(expiredCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deadline exceeded before commit")

	// detachCommitContext: nil and parent-canceled with value preserved.
	detachedNil, cancelNil := detachCommitContext(nil) //nolint:staticcheck // intentionally testing nil context guard
	defer cancelNil()
	_, hasDeadline := detachedNil.Deadline()
	assert.True(t, hasDeadline)

	type ctxKey string
	parentCtx, parentCancel := context.WithCancel(context.WithValue(context.Background(), ctxKey("k"), "v"))
	detached, cancelDetached := detachCommitContext(parentCtx)
	defer cancelDetached()
	parentCancel()
	assert.NoError(t, detached.Err())
	assert.Equal(t, "v", detached.Value(ctxKey("k")))

	// withAtomicCommit: pre-canceled, fn error, fn success.
	invoked := false
	err = withAtomicCommit(canceledCtx, func(context.Context) error {
		invoked = true
		return nil
	})
	require.Error(t, err)
	assert.False(t, invoked)

	err = withAtomicCommit(context.Background(), func(context.Context) error {
		return errors.New("write failed")
	})
	require.Error(t, err)

	err = withAtomicCommit(context.Background(), func(commitCtx context.Context) error {
		assert.NoError(t, commitCtx.Err())
		return nil
	})
	require.NoError(t, err)
}

type wave4CustomFloat64 float64
type wave4CustomFloat32 float32

func TestStorageWave4_CompressedSnapshotCodec_CompressExpandAndSanitize(t *testing.T) {
	refTime := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	dict := &SnapshotDictionary{
		FieldNames: map[int]string{1: "id", 2: "tags", 3: "created_at", 4: "nested", 5: "metrics"},
		Values:     map[int]string{1: "active"},
		Patterns:   map[int]string{1: "OBJ-{n}"},
	}
	input := []map[string]any{
		{
			"id":         "OBJ-001",
			"tags":       []string{"active", "OBJ-002", "plain"},
			"created_at": refTime.Add(90 * time.Second).Format(time.RFC3339),
			"nested":     map[string]any{"items": []any{"active", float64(math.NaN()), float32(math.Inf(1)), float32(1.5), 42}},
			"metrics":    math.Inf(-1),
			"version":    "v0.11.49",
		},
	}

	comp, err := CompressObjects(input, dict, refTime)
	require.NoError(t, err)
	require.Len(t, comp, 1)

	expanded, err := ExpandObjects(comp, dict, refTime)
	require.NoError(t, err)
	require.Len(t, expanded, 1)
	assert.Equal(t, "OBJ-001", expanded[0]["id"])
	assert.Equal(t, "v0.11.49", expanded[0]["version"])
	assert.Equal(t, refTime.Add(90*time.Second).Format(time.RFC3339), expanded[0]["created_at"])

	// Explicitly exercise expandValue on nested CompressedObject value.
	coExpanded, err := expandValue(CompressedObject{"f1": "v1"}, "nested", dict, refTime)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": "active"}, coExpanded)

	// Exercise every branch of sanitizeNonFiniteFloats including reflect paths.
	assert.Nil(t, sanitizeNonFiniteFloats((*SnapshotData)(nil)))
	sanitizedSnap := sanitizeNonFiniteFloats(&SnapshotData{
		Objects: []CompressedObject{{"nan": math.NaN(), "inf": float32(math.Inf(-1)), "ok": 3.5}},
	}).(*SnapshotData)
	assert.Equal(t, 0.0, sanitizedSnap.Objects[0]["nan"])
	assert.Equal(t, float32(0.0), sanitizedSnap.Objects[0]["inf"])

	assert.NotNil(t, sanitizeNonFiniteFloats([]map[string]any{{"a": math.NaN()}}))
	assert.NotNil(t, sanitizeNonFiniteFloats([]any{wave4CustomFloat64(math.NaN()), wave4CustomFloat64(2.5), wave4CustomFloat32(math.Inf(1)), wave4CustomFloat32(1.25)}))
	assert.NotNil(t, sanitizeNonFiniteFloats([]int{1, 2}))
	assert.NotNil(t, sanitizeNonFiniteFloats(map[int]float64{1: math.NaN(), 2: 4.5}))
}

func TestStorageWave4_CompressedSnapshotCodec_ChecksumAndFileIO(t *testing.T) {
	// CalculateChecksum: nil snapshot, non-finite float fallback, unmarshalable error.
	_, err := CalculateChecksum(nil)
	require.Error(t, err)

	nanCS := &CompressedSnapshot{
		Header: &SnapshotHeader{FormatVersion: CompressedSnapshotFormatVersion},
		Data:   &SnapshotData{Objects: []CompressedObject{{"f": math.NaN()}}},
	}
	sum, err := CalculateChecksum(nanCS)
	require.NoError(t, err)
	assert.Len(t, sum, 64)

	badCS := &CompressedSnapshot{
		Header: &SnapshotHeader{FormatVersion: CompressedSnapshotFormatVersion},
		Data:   &SnapshotData{Objects: []CompressedObject{{"bad": func() {}}}},
	}
	_, err = CalculateChecksum(badCS)
	require.Error(t, err)

	// WriteCompressedSnapshot errors and round-trip with ReadCompressedSnapshot.
	tmpDir := t.TempDir()
	require.Error(t, WriteCompressedSnapshot(nil, filepath.Join(tmpDir, "nil.csnap")))

	blocker := filepath.Join(tmpDir, "blocker-file")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	validCS := &CompressedSnapshot{
		Header:     &SnapshotHeader{FormatVersion: CompressedSnapshotFormatVersion, ObjectCount: 1},
		Dictionary: &SnapshotDictionary{FieldNames: map[int]string{1: "id"}, Values: map[int]string{}},
		Data:       &SnapshotData{Objects: []CompressedObject{{"f1": "OBJ-1"}}},
	}
	require.Error(t, WriteCompressedSnapshot(validCS, filepath.Join(blocker, "sub", "out.csnap")))

	snapPath := filepath.Join(tmpDir, "ok.csnap")
	require.NoError(t, WriteCompressedSnapshot(validCS, snapPath))
	gotCS, err := ReadCompressedSnapshot(snapPath)
	require.NoError(t, err)
	assert.Equal(t, validCS.Header.Checksum, gotCS.Header.Checksum)

	// ReadCompressedSnapshot: missing file, corrupt YAML, checksum mismatch.
	_, err = ReadCompressedSnapshot(filepath.Join(tmpDir, "missing.csnap"))
	require.Error(t, err)

	corruptPath := filepath.Join(tmpDir, "corrupt.csnap")
	require.NoError(t, fileutil.WriteFile(corruptPath, []byte(":::bad-yaml:::\n\t["), paths.FilePerm644))
	_, err = ReadCompressedSnapshot(corruptPath)
	require.Error(t, err)

	tamperedPath := filepath.Join(tmpDir, "tampered.csnap")
	require.NoError(t, fileutil.WriteFile(tamperedPath, []byte("header:\n  checksum: deadbeef\ndata:\n  objects:\n    - f1: OBJ-1\n"), paths.FilePerm644))
	_, err = ReadCompressedSnapshot(tamperedPath)
	require.Error(t, err)
}

func TestStorageWave4_DarwinSyncQueueShutdownHandler_AllMethods(t *testing.T) {
	t.Cleanup(filecas.ResetDarwinSyncShutdownForTesting)

	h := &DarwinSyncQueueShutdownHandler{}
	assert.Equal(t, "darwin_cas_fsync_queue", h.GetName())
	assert.True(t, h.IsCritical())
	assert.GreaterOrEqual(t, h.GetPendingCount(), int64(0))
	require.NoError(t, h.InitiateShutdown())
	require.NoError(t, h.Drain(context.Background()))
	assert.True(t, h.IsDrained())
}
