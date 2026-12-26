package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave8FailYAMLMarshaler struct{}

func (wave8FailYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("wave8 forced yaml marshal failure")
}

type wave8CASUpdateStub struct {
	hash        string
	hashErr     error
	updateErr   error
	idChangeErr error
	lastBucket  string
	updatedIDs  []string
}

func (s *wave8CASUpdateStub) GetHashForID(_ string) (string, error) {
	return s.hash, s.hashErr
}

func (s *wave8CASUpdateStub) Update(objectID string, _ []byte, targetBucketDir ...string) error {
	s.updatedIDs = append(s.updatedIDs, objectID)
	if len(targetBucketDir) > 0 {
		s.lastBucket = targetBucketDir[0]
	}
	return s.updateErr
}

func (s *wave8CASUpdateStub) UpdateWithIDChange(_, newID string, _ []byte) error {
	s.updatedIDs = append(s.updatedIDs, newID)
	return s.idChangeErr
}

type wave8BulkGraphConn struct {
	mockGraphConnection
	getNodeFn      func(ctx context.Context, id string, labels []string) (*provider.Node, error)
	executeBatchFn func(ctx context.Context, ops []provider.Operation) (*provider.BatchResult, error)
}

func (c *wave8BulkGraphConn) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if c.getNodeFn != nil {
		return c.getNodeFn(ctx, id, labels)
	}
	return c.mockGraphConnection.GetNode(ctx, id, labels)
}

func (c *wave8BulkGraphConn) ExecuteBatch(ctx context.Context, ops []provider.Operation) (*provider.BatchResult, error) {
	if c.executeBatchFn != nil {
		return c.executeBatchFn(ctx, ops)
	}
	return c.mockGraphConnection.ExecuteBatch(ctx, ops)
}

func newWave8BulkGraphStorage(t *testing.T, conn *wave8BulkGraphConn) *GraphObjectStorage {
	t.Helper()
	t.Setenv(zqkenv.RawMockGraph().Name(), "true")
	g, err := NewGraphObjectStorage(conn, "")
	require.NoError(t, err)
	return g
}

func newWave8UpdatePrep(ctx context.Context, secCtx *SecurityContext, id, kind string, obj map[string]any) *fileObjectUpdatePrep {
	return &fileObjectUpdatePrep{
		ctx:                     ctx,
		secCtx:                  secCtx,
		id:                      id,
		kind:                    kind,
		existing:                obj,
		updates:                 map[string]any{objects.FieldKeyTitle: "Updated"},
		effectiveUpdates:        map[string]any{objects.FieldKeyTitle: "Updated"},
		previousStateForJournal: map[string]any{objects.FieldKeyID: id, objects.FieldKeyKind: kind},
	}
}

func makeWave8BulkJob(id string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   objects.KindSchedulerJob,
		objects.FieldKeyStatus: objects.ObjectStatusPending,
		objects.FieldKeyName:   id,
	}
}

func TestWave8UpdatePersist_DraftPlaneMaterializeAndDemote(t *testing.T) {
	env := newWave1TestEnv(t)
	ctx := env.cliCtx

	// 1. Demote CAS-backed goal to draft plane via persistDraftPlaneUpdate.
	goalID := "GOAL-W8-DEMOTE-1"
	wave1CreateGoalObject(t, env.fos, ctx, env.secCtx, goalID, "Demote Target")
	demoteObj := map[string]any{
		objects.FieldKeyID:          goalID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Demote Target",
		objects.FieldKeyDescription: "Now conceptual",
		objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
	}
	prep := newWave8UpdatePrep(ctx, env.secCtx, goalID, objects.KindGoal, demoteObj)
	prep.oldState = objects.ObjectStatusActive
	prep.newState = objects.ObjectStatusConceptual
	require.NoError(t, env.fos.persistFileObjectUpdate(prep))
	assert.True(t, env.fos.objectDraftPlaneExists(objects.KindGoal, goalID))

	// 2. Membrane park: draft without description stays on draft plane even when status=active.
	parkID := "GOAL-W8-PARK-1"
	require.NoError(t, env.fos.WriteObjectToDraftPlane(parkID, objects.KindGoal, []byte("id: GOAL-W8-PARK-1\nkind: goal\ntitle: Park\nstatus: conceptual\n")))
	parkPrep := newWave8UpdatePrep(ctx, env.secCtx, parkID, objects.KindGoal, map[string]any{
		objects.FieldKeyID:     parkID,
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyTitle:  "Park",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	require.NoError(t, env.fos.persistFileObjectUpdate(parkPrep))
	assert.True(t, env.fos.objectDraftPlaneExists(objects.KindGoal, parkID))

	// 3. Materialize draft plane to CAS with break-glass explicit updated_at/updated_by.
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "wave8-breakglass")
	matPrep := newWave8UpdatePrep(bgCtx, env.secCtx, parkID, objects.KindGoal, map[string]any{
		objects.FieldKeyID:          parkID,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Materialized",
		objects.FieldKeyDescription: "Ready for CAS",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	})
	matPrep.updates = map[string]any{
		objects.FieldKeyUpdatedAt: "2026-01-02T03:04:05Z",
		objects.FieldKeyUpdatedBy: "breakglass-actor",
	}
	require.NoError(t, env.fos.persistFileObjectUpdate(matPrep))
	assert.False(t, env.fos.objectDraftPlaneExists(objects.KindGoal, parkID))
	assert.Equal(t, "breakglass-actor", matPrep.existing[objects.FieldKeyUpdatedBy])

	// 4. Marshal errors in stayOnDraftPlane and materializeDraftPlaneUpdateToCAS.
	badPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-BAD", objects.KindGoal, map[string]any{"bad": wave8FailYAMLMarshaler{}})
	assert.Error(t, env.fos.persistDraftPlaneUpdate(ctx, badPrep, true, true))
	assert.Error(t, env.fos.materializeDraftPlaneUpdateToCAS(ctx, badPrep))
	assert.NoError(t, env.fos.removeCASBlobIfDemotingToDraft(parkID, objects.KindGoal, true))
}

func TestWave8UpdatePersist_WriteBehindPathsAndErrors(t *testing.T) {
	env := newWave1TestEnv(t)
	ctx := env.cliCtx

	prevWAL, prevBuf := env.fos.loadWAL(), env.fos.loadWriteBuffer()
	env.fos.storeWAL(nil)
	env.fos.storeWriteBuffer(nil)
	t.Cleanup(func() { env.fos.storeWAL(prevWAL); env.fos.storeWriteBuffer(prevBuf) })

	basePrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-WB-1", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-WB-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	handled, err := env.fos.persistWriteBehindUpdate(ctx, basePrep)
	require.NoError(t, err)
	assert.False(t, handled)
	wave1CreateGoalObject(t, env.fos, ctx, env.secCtx, "GOAL-W8-WB-1", "WB Goal")

	const longDesc = "Wave 8 detailed description for CAS membrane"
	skipPrep := newWave8UpdatePrep(WithSkipWriteBehind(ctx), env.secCtx, "GOAL-W8-WB-1", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-WB-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "WB Direct CAS", objects.FieldKeyDescription: longDesc, objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	require.NoError(t, env.fos.persistFileObjectUpdate(skipPrep))
	BuildPathAliasCacheForProject(env.root)
	streamDirectPrep := newWave8UpdatePrep(WithSkipWriteBehind(ctx), env.secCtx, "AUD-W8-DIRECT-1", objects.KindAuditEvent, map[string]any{
		objects.FieldKeyID: "AUD-W8-DIRECT-1", objects.FieldKeyKind: objects.KindAuditEvent, objects.FieldKeyStatus: objects.ObjectStatusCompleted,
	})
	require.NoError(t, env.fos.persistFileObjectUpdate(streamDirectPrep))
	require.NotNil(t, attachWave2WALAndBuffer(t, env.fos, env.root, false))

	badPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-WB-BAD", objects.KindGoal, map[string]any{"bad": wave8FailYAMLMarshaler{}})
	handled, err = env.fos.persistWriteBehindUpdate(ctx, badPrep)
	assert.True(t, handled)
	assert.Error(t, err)

	streamPrep := newWave8UpdatePrep(ctx, env.secCtx, "AUD-W8-WB-1", objects.KindAuditEvent, map[string]any{
		objects.FieldKeyID: "AUD-W8-WB-1", objects.FieldKeyKind: objects.KindAuditEvent, objects.FieldKeyStatus: objects.ObjectStatusCompleted,
	})
	require.NoError(t, env.fos.persistFileObjectUpdate(streamPrep))

	deltaPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-WB-1", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-WB-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "WB Goal Delta", objects.FieldKeyDescription: longDesc, objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	deltaPrep.runtimeDeltaOnly = true
	handled, err = env.fos.persistWriteBehindUpdate(ctx, deltaPrep)
	require.NoError(t, err)
	assert.True(t, handled)
	deltaPrep.runtimeDeltaOnly = false
	handled, err = env.fos.persistWriteBehindUpdate(ctx, deltaPrep)
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Error(t, env.fos.applyWriteBehindCASOrDelta(&wave8CASUpdateStub{updateErr: errors.New("cas err")}, deltaPrep, []byte("id: x\n")))

	unkPrep := newWave8UpdatePrep(ctx, env.secCtx, "UNK-W8-1", "unknown_kind_w8", map[string]any{objects.FieldKeyID: "UNK-W8-1"})
	fp, err := env.fos.applyWriteBehindUpdateToCurrentState(ctx, unkPrep, []byte("id: UNK-W8-1\n"))
	require.NoError(t, err)
	assert.Empty(t, fp)

	require.NotNil(t, attachWave2WALAndBuffer(t, env.fos, env.root, true))
	handled, err = env.fos.persistWriteBehindUpdate(ctx, deltaPrep)
	assert.True(t, handled)
	assert.Error(t, err)
}

func TestWave8UpdatePersist_CASCommitBucketHashAndNotifications(t *testing.T) {
	env := newWave1TestEnv(t)
	ctx := env.cliCtx

	assert.Empty(t, env.fos.readCASHashForUpdate(nil, "X"))
	assert.Empty(t, env.fos.readCASHashForUpdate(&wave8CASUpdateStub{hashErr: errors.New("io err")}, "X"))
	assert.Equal(t, "abc123", env.fos.readCASHashForUpdate(&wave8CASUpdateStub{hash: "abc123"}, "X"))

	p := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-C1", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-C1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "C1", objects.FieldKeyDescription: "Wave 8 detailed description for CAS membrane", objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	stub := &wave8CASUpdateStub{}
	p.runtimeDeltaOnly = true
	require.NoError(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, []byte("id: GOAL-W8-C1\n"), ""))
	p.runtimeDeltaOnly = false

	p.idUpdated = true
	p.newID = "GOAL-W8-C2"
	require.NoError(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, []byte("id: GOAL-W8-C2\n"), ""))
	stub.idChangeErr = errors.New("rename failed")
	assert.Error(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, []byte("id: GOAL-W8-C2\n"), ""))
	stub.idChangeErr = nil
	p.idUpdated = false

	validYAML := []byte("id: GOAL-W8-C1\nkind: goal\ntitle: C1\ndescription: Wave 8 detailed description for CAS membrane\nstatus: active\n")
	require.NoError(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, validYAML, "/tmp/bucket-a"))
	assert.Equal(t, "/tmp/bucket-a", stub.lastBucket)
	require.NoError(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, validYAML, ""))
	stub.updateErr = errors.New("cas fail")
	assert.Error(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, validYAML, "/tmp/bucket-a"))
	assert.Error(t, env.fos.commitCASOrRuntimeDeltaUpdate(ctx, stub, p, validYAML, ""))

	emptyRootFOS := &FileObjectStorage{}
	assert.Error(t, emptyRootFOS.persistDraftPlaneUpdate(ctx, p, true, true))
	shortDescPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-SHORT", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-SHORT", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Short Desc", objects.FieldKeyDescription: "short", objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	assert.Error(t, env.fos.persistDraftPlaneUpdate(ctx, shortDescPrep, true, false))

	// Error when deleting draft plane after CAS materialize (non-empty dir at draft path).
	dirDraftID := "GOAL-W8-MAT-DIRERR"
	dirDraftPath := env.fos.objectDraftPlanePath(objects.KindGoal, dirDraftID)
	require.NoError(t, fileutil.MkdirAll(dirDraftPath, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(dirDraftPath, "child"), []byte("x")))
	dirDraftPrep := newWave8UpdatePrep(ctx, env.secCtx, dirDraftID, objects.KindGoal, map[string]any{
		objects.FieldKeyID: dirDraftID, objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Dir Err Goal", objects.FieldKeyDescription: "Wave 8 detailed description for CAS membrane", objects.FieldKeyStatus: objects.ObjectStatusActive,
	})
	assert.Error(t, env.fos.materializeDraftPlaneUpdateToCAS(ctx, dirDraftPrep))

	badPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-C1", objects.KindGoal, map[string]any{"bad": wave8FailYAMLMarshaler{}})
	assert.Error(t, env.fos.persistCASFileObjectUpdate(ctx, badPrep))
	assert.Error(t, env.fos.persistCASFileObjectUpdate(ctx, newWave8UpdatePrep(ctx, env.secCtx, "UNK-1", "unknown_kind_w8", map[string]any{objects.FieldKeyID: "UNK-1"})))
	assert.Error(t, env.fos.persistCASFileObjectUpdate(ctx, shortDescPrep))
	assert.Empty(t, env.fos.resolveUpdateTargetBucketDir(ctx, "GOAL-W8-C1", "not_a_known_kind", map[string]any{}))
	assert.NotEmpty(t, env.fos.resolveUpdateTargetBucketDir(ctx, "SCH-W8-BKT-1", objects.KindSchedulerJob, map[string]any{"created_at": "2026-06-01T00:00:00Z"}))
	assert.Empty(t, env.fos.resolveUpdateTargetBucketDir(ctx, "SCH-W8-BKT-1", objects.KindSchedulerJob, map[string]any{}))
	env.fos.updateHashRegistryOnCASChange(ctx, objects.KindGoal, "GOAL-W8-C1", "GOAL-W8-C2", true, validYAML)
}

func TestWave8UpdatePersist_CASRenameAndFinalizeNotifications(t *testing.T) {
	env := newWave1TestEnv(t)
	ctx := env.cliCtx

	wave1CreateGoalObject(t, env.fos, ctx, env.secCtx, "GOAL-W8-FIN", "Wave 8 Finalize Goal")
	finPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-FIN", objects.KindGoal, map[string]any{
		objects.FieldKeyID: "GOAL-W8-FIN-NEW", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Wave 8 Renamed Goal", objects.FieldKeyDescription: "Wave 8 detailed description for CAS membrane", objects.FieldKeyStatus: objects.ObjectStatusCompleted,
	})
	finPrep.idUpdated = true
	finPrep.newID = "GOAL-W8-FIN-NEW"
	finPrep.oldState = objects.ObjectStatusActive
	finPrep.newState = objects.ObjectStatusCompleted
	require.NoError(t, env.fos.persistCASFileObjectUpdate(ctx, finPrep))
	env.fos.triggerUpdateLifecycleHook(ctx, objects.KindGoal, objects.ObjectStatusActive, objects.ObjectStatusActive, finPrep.existing)

	// Blocked runtime delta root triggers WriteRuntimeDeltaCurrentState error logs in both direct & write-behind paths.
	blockerFile := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blockerFile, []byte("x")))
	blockedFOS := &FileObjectStorage{projectRoot: blockerFile}
	rtPrep := newWave8UpdatePrep(ctx, env.secCtx, "GOAL-W8-RT", objects.KindGoal, map[string]any{objects.FieldKeyID: "GOAL-W8-RT"})
	rtPrep.runtimeDeltaOnly = true
	require.NoError(t, blockedFOS.applyWriteBehindCASOrDelta(&wave8CASUpdateStub{}, rtPrep, []byte("id: x\n")))
	assert.Error(t, blockedFOS.commitCASOrRuntimeDeltaUpdate(ctx, &wave8CASUpdateStub{}, rtPrep, []byte("id: x\n"), ""))
}

func setupWave8BulkGraphFixture(t *testing.T) (context.Context, *SecurityContext, *wave8BulkGraphConn, *GraphObjectStorage) {
	t.Helper()
	conn := &wave8BulkGraphConn{mockGraphConnection: mockGraphConnection{nodes: map[string]provider.Node{}}}
	g := newWave8BulkGraphStorage(t, conn)
	return context.Background(), pkgctx.NewSystemSecurityContext(), conn, g
}

func TestWave8GraphBulk_CreatePrepFailures(t *testing.T) {
	ctx, sec, conn, g := setupWave8BulkGraphFixture(t)

	emptyRes, err := g.BulkCreate(ctx, sec, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, emptyRes.TotalCount)

	conn.nodes["SCH-EXISTS"] = provider.Node{ID: "SCH-EXISTS", Labels: []string{"SchedulerJob", "Entity"}}
	conn.getNodeFn = func(_ context.Context, id string, _ []string) (*provider.Node, error) {
		switch id {
		case "SCH-RETRY":
			return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"}
		case "SCH-PLAINERR":
			return nil, errors.New("plain io err")
		case "SCH-EXISTS":
			n := conn.nodes[id]
			return &n, nil
		default:
			return nil, nil
		}
	}
	failObjs := []map[string]any{
		{objects.FieldKeyID: "NO-KIND"},
		{objects.FieldKeyID: "SCH-RETRY", objects.FieldKeyKind: objects.KindSchedulerJob},
		{objects.FieldKeyID: "SCH-PLAINERR", objects.FieldKeyKind: objects.KindSchedulerJob},
		{objects.FieldKeyID: "SCH-EXISTS", objects.FieldKeyKind: objects.KindSchedulerJob},
	}
	prepRes, err := g.BulkCreate(ctx, sec, failObjs)
	require.NoError(t, err)
	assert.Equal(t, 4, prepRes.FailureCount)

	noWrite := &SecurityContext{AccountID: "ro", Permissions: []string{"read:*"}}
	permRes, err := g.BulkCreate(ctx, noWrite, []map[string]any{{objects.FieldKeyID: "SCH-P1", objects.FieldKeyKind: objects.KindSchedulerJob}})
	require.NoError(t, err)
	assert.Equal(t, 1, permRes.FailureCount)
}

func TestWave8GraphBulk_CreateBatchOutcomes(t *testing.T) {
	ctx, sec, conn, g := setupWave8BulkGraphFixture(t)

	conn.getNodeFn = func(_ context.Context, _ string, _ []string) (*provider.Node, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeNodeNotFound, Message: "missing"}
	}
	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "batch transient"}
	}
	r1, err := g.BulkCreate(ctx, sec, []map[string]any{makeWave8BulkJob("SCH-B0")})
	require.NoError(t, err)
	assert.Equal(t, 1, r1.FailureCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 0, FailureCount: 0}, nil
	}
	r2, err := g.BulkCreate(ctx, sec, []map[string]any{makeWave8BulkJob("SCH-B1")})
	require.NoError(t, err)
	assert.Equal(t, 1, r2.SuccessCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 99}, nil
	}
	r3, err := g.BulkCreate(ctx, sec, []map[string]any{makeWave8BulkJob("SCH-B2")})
	require.NoError(t, err)
	assert.Equal(t, 1, r3.SuccessCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 1, FailureCount: 1, Errors: []error{errors.New("partial fail")}}, nil
	}
	r4, err := g.BulkCreate(ctx, sec, []map[string]any{makeWave8BulkJob("SCH-B3"), makeWave8BulkJob("SCH-B4")})
	require.NoError(t, err)
	assert.Equal(t, 1, r4.SuccessCount)
	assert.Equal(t, 1, r4.FailureCount)
}

func setupWave8BulkUpdateFixture(t *testing.T) (context.Context, *SecurityContext, *wave8BulkGraphConn, *GraphObjectStorage) {
	t.Helper()
	ctx, _, conn, g := setupWave8BulkGraphFixture(t)
	conn.nodes["SCH-UPD-1"] = provider.Node{
		ID:     "SCH-UPD-1",
		Labels: []string{"SchedulerJob", "Entity"},
		Properties: map[string]any{
			objects.FieldKeyID: "SCH-UPD-1", objects.FieldKeyKind: objects.KindSchedulerJob,
			objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyTitle: "Upd1",
			objects.FieldKeyUpdatedAt: "2026-01-01T00:00:00Z", "built_in": true,
			"job_type": "run_wrapper", "trigger_type": "immediate",
			"meta": map[string]any{"a": "1"}, "drop_me": "bye",
		},
	}
	return ctx, wave1AdminSecCtx("admin-w8"), conn, g
}

func TestWave8GraphBulk_UpdateAndGetBoundaries(t *testing.T) {
	ctx, sec, conn, g := setupWave8BulkUpdateFixture(t)

	res, err := g.BulkUpdate(ctx, sec, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, res.TotalCount)

	conn.nodes["NO-KIND-NODE"] = provider.Node{ID: "NO-KIND-NODE", Labels: []string{"Entity"}, Properties: map[string]any{objects.FieldKeyID: "NO-KIND-NODE"}}

	prepErrRes, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{
		{ID: "MISSING-ID", Updates: map[string]any{objects.FieldKeyTitle: "x"}},
		{ID: "NO-KIND-NODE", Updates: map[string]any{objects.FieldKeyTitle: "x"}},
		{ID: "SCH-UPD-1", Updates: map[string]any{ConstStreamExpectedUpdatedAt: "stale-ts"}},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, prepErrRes.FailureCount)

	roSec := &SecurityContext{AccountID: "ro", Permissions: []string{"read:*"}}
	roRes, err := g.BulkUpdate(ctx, roSec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: map[string]any{objects.FieldKeyTitle: "x"}}})
	require.NoError(t, err)
	assert.Equal(t, 1, roRes.FailureCount)

	bgRes, err := g.BulkGet(ctx, sec, []string{"SCH-UPD-1", "MISSING-GET"})
	require.NoError(t, err)
	assert.Equal(t, 1, bgRes.SuccessCount)
	assert.Equal(t, 1, bgRes.FailureCount)
}

func TestWave8GraphBulk_UpdateBatchOutcomesAndValidation(t *testing.T) {
	ctx, sec, conn, g := setupWave8BulkUpdateFixture(t)

	g.validator = &wave1StubValidator{}
	patch := map[string]any{
		ConstStreamExpectedUpdatedAt: "2026-01-01T00:00:00Z",
		objects.FieldKeyID:           "IGNORED",
		objects.FieldKeyCreatedBy:    "admin-w8",
		"drop_me":                    FieldUnset,
		"meta":                       map[string]any{"b": "2"},
		objects.FieldKeyStatus:       objects.ObjectStatusArchived,
	}
	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "upd transient"}
	}
	u1, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: patch}})
	require.NoError(t, err)
	assert.Equal(t, 1, u1.FailureCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 0, FailureCount: 0}, nil
	}
	u2, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: patch}})
	require.NoError(t, err)
	assert.Equal(t, 1, u2.SuccessCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 99}, nil
	}
	uClamp, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: patch}})
	require.NoError(t, err)
	assert.Equal(t, 1, uClamp.SuccessCount)

	conn.executeBatchFn = func(_ context.Context, _ []provider.Operation) (*provider.BatchResult, error) {
		return &provider.BatchResult{SuccessCount: 0, FailureCount: 1, Errors: []error{errors.New("upd partial")}}, nil
	}
	u3, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: patch}})
	require.NoError(t, err)
	assert.Equal(t, 1, u3.FailureCount)

	g.validator = &wave1StubValidator{validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
		return nil, errors.New("val err")
	}}
	uVal, err := g.BulkUpdate(ctx, sec, []BulkUpdateItem{{ID: "SCH-UPD-1", Updates: map[string]any{objects.FieldKeyTitle: "bad"}}})
	require.NoError(t, err)
	assert.Equal(t, 1, uVal.FailureCount)
}

func TestWave8ReverseRefSync_UnboundReloadFlushAndDebounce(t *testing.T) {
	resetReverseRefSyncWithCleanup(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(rootA)
		StopReverseReferenceIndexPersistForTest(rootB)
		EvictReverseReferenceIndexForProject(rootA)
		EvictReverseReferenceIndexForProject(rootB)
	})

	assert.False(t, isTestProjectRootUnbound(""))
	forEachTestProjectRootKey("", func(_ string) { t.Fatal("unexpected callback") })
	BindReverseReferenceIndexProjectRoot("")
	stopDebouncedCachePersistenceForTestShutdown("")
	WarmReverseReferenceIndex("")
	assert.Nil(t, getUnreadyReverseReferenceIndex(""))

	linkPath := filepath.Join(t.TempDir(), "symroot")
	require.NoError(t, fileutil.Symlink(rootA, linkPath))
	markTestProjectRootUnbound(linkPath)
	assert.True(t, isTestProjectRootUnbound(rootA))
	assert.True(t, isTestProjectRootUnbound(linkPath))
	unmarkTestProjectRootUnbound(linkPath)
	assert.False(t, isTestProjectRootUnbound(rootA))

	var nilIdx *ReverseReferenceIndex
	deferReverseReferenceIndexLoad(nilIdx, rootA)
	nilIdx.loadDeferredReverseReferenceIndex()
	seedReadyReverseReferenceCacheForTest(t, rootA)
	seedReadyReverseReferenceCacheForTest(t, rootB)
	BindReverseReferenceIndexProjectRoot(rootA)
	require.True(t, GetGlobalReverseReferenceIndex().IsReady())
	BindReverseReferenceIndexProjectRoot(rootB)
	require.True(t, GetGlobalReverseReferenceIndex().IsReady())

	idxB := GetGlobalReverseReferenceIndex()
	reloadReverseReferenceIndexIfDiskChanged(nil, rootB)
	reloadReverseReferenceIndexIfDiskChanged(idxB, "")
	idxB.AddReference("BLI-W8-SYNC-1", "PRI-W8-SYNC-1")
	require.NoError(t, idxB.SaveCache(rootB))

	extIdx := NewReverseReferenceIndexForProject(rootB)
	extIdx.AddReference("BLI-W8-EXT-1", "PRI-W8-EXT-1")
	extIdx.AddReference("BLI-W8-EXT-2", "PRI-W8-EXT-2")
	require.NoError(t, extIdx.SaveCache(rootB))
	reloadReverseReferenceIndexIfDiskChanged(idxB, rootB)
	assert.Contains(t, idxB.GetDependents("PRI-W8-EXT-1"), "BLI-W8-EXT-1")

	cachePath := idxB.GetCacheFilePath(rootB)
	require.NoError(t, fileutil.WriteStandardFile(cachePath, []byte("{corrupt-json-longer-payload}")))
	reloadReverseReferenceIndexIfDiskChanged(idxB, rootB)

	logReverseReferenceSaveErr(nil)
	logReverseReferenceSaveErr(errors.New("sample save err"))
	assert.Equal(t, rootB, resolveReverseReferenceProjectRoot(""))
	assert.Equal(t, rootA, resolveFlushTargetRoot(rootA))
	scheduleReverseReferenceIndexPersist(rootB)
	scheduleReverseReferenceIndexPersist(rootB)
	FlushPendingReverseReferenceIndexPersist()
	FlushReverseReferenceIndexPersist()
	afterReverseReferenceIndexMutationForProject(rootB)
	stopDebouncedCachePersistenceForTestShutdown(rootB)
	StopReverseReferenceIndexPersistForTest("")
}

func TestWave8ReverseRefSync_WarmUnreadableAndRelativeRoot(t *testing.T) {
	resetReverseRefSyncWithCleanup(t)
	rootA := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(rootA)
		EvictReverseReferenceIndexForProject(rootA)
	})
	seedReadyReverseReferenceCacheForTest(t, rootA)

	markTestProjectRootUnbound("wave8-rel-root")
	assert.True(t, isTestProjectRootUnbound("wave8-rel-root"))
	unmarkTestProjectRootUnbound("wave8-rel-root")

	GetGlobalReverseReferenceIndex().Clear()
	WarmReverseReferenceIndex(rootA)
	ensureReverseReferenceIndexLoaded(rootA)

	unreadableRoot := t.TempDir()
	t.Cleanup(func() { EvictReverseReferenceIndexForProject(unreadableRoot) })
	badCachePath := GetReverseReferenceIndexForProject(unreadableRoot).GetCacheFilePath(unreadableRoot)
	require.NoError(t, fileutil.MkdirAll(badCachePath, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(badCachePath, "child"), []byte("x")))
	ensureReverseReferenceIndexLoadedForIndex(GetReverseReferenceIndexForProject(unreadableRoot), unreadableRoot)
	require.NoError(t, persistReverseReferenceIndexSnapshot(unreadableRoot, true))
	unreadyIdx := GetReverseReferenceIndexForProject(unreadableRoot)
	unreadyIdx.isReady.Store(true)
	assert.Error(t, persistReverseReferenceIndexSnapshot(unreadableRoot, true))
	unreadyIdx.isReady.Store(false)
	afterReverseReferenceIndexMutationForProject(unreadableRoot)
}

func TestWave8ReverseRefIndex_CoreDeltasFallbackAndScan(t *testing.T) {
	EvictReverseReferenceIndexForProject("")
	var nilIdx *ReverseReferenceIndex
	nilIdx.setProjectRoot("/tmp/ignored")
	assert.Empty(t, nilIdx.projectRootFast())
	nilIdx.refreshIfDiskCacheChanged()

	bare := NewReverseReferenceIndex()
	assert.Empty(t, bare.GetCacheFilePath(""))
	bare.cacheDir = t.TempDir()
	assert.Contains(t, bare.GetCacheFilePath(""), reverseReferenceIndexFile)
	bare.setProjectRoot("")
	bare.index = nil
	bare.forwardIndex = nil
	assert.Equal(t, 0, bare.ReferencedIDCount())
	assert.Nil(t, bare.GetReferencedObjectIDs(""))
	assert.Nil(t, bare.GetReferencedObjectIDs("OBJ-1"))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := bare.GetDependentsWithContext(canceledCtx, "REF-1")
	assert.Error(t, err)
	deps, err := bare.GetDependentsWithContext(context.Background(), "REF-1")
	require.NoError(t, err)
	assert.Empty(t, deps)

	bare.AddReference("", "R1")
	bare.RemoveReference("", "R1")
	bare.RemoveReference("O1", "R1")
	bare.RemoveObject("")
	bare.RemoveObject("O1")
	bare.UpdateReferences("", nil, nil)

	idx := NewReverseReferenceIndexForProject(t.TempDir())
	idx.mu.Lock()
	idx.activeMerges = 2
	idx.forwardIndex = nil
	idx.addReferenceLocked("O1", "R1")
	idx.addReferenceLocked("O2", "R1")
	idx.recordMergeDeltaLocked(reverseRefDelta{kind: reverseRefDeltaAdd, objectID: "O3", referencedID: "R2"})
	idx.recordMergeDeltaLocked(reverseRefDelta{kind: reverseRefDeltaRemove, objectID: "O3", referencedID: "R2"})
	idx.recordMergeDeltaLocked(reverseRefDelta{kind: reverseRefDeltaAdd, objectID: "O4", referencedID: "R3"})
	idx.recordMergeDeltaLocked(reverseRefDelta{kind: reverseRefDeltaRemoveObject, objectID: "O4"})
	deltas := append([]reverseRefDelta(nil), idx.mergeDeltas...)
	idx.forwardIndex = nil
	idx.removeObjectLocked("O1")
	idx.applyMergeDeltasLocked(deltas)
	idx.releaseActiveMergeLocked()
	idx.releaseActiveMergeLocked()
	idx.mu.Unlock()
	assert.NotContains(t, idx.GetDependents("R1"), "O1")
	assert.Empty(t, idx.GetDependents("R3"))

	scanRoot := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(scanRoot)
	goalDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindGoal))
	reqDir := filepath.Join(processDir, objects.GetDirectoryFromKind(objects.KindRequirement))
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(reqDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goalDir, "GOAL-SCAN-1.yaml"), []byte("kind: goal\ntitle: G\nstatus: active\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(reqDir, "REQ-SCAN-1.yaml"), []byte("id: REQ-SCAN-1\nkind: requirement\nstatus: active\ngoal_refs:\n  - GOAL-SCAN-1\n  - GOAL-SCAN-1\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(reqDir, "BROKEN.yaml"), []byte(":::bad: [yaml\n")))
	scanIdx := NewReverseReferenceIndex()
	require.NoError(t, scanIdx.BuildFromScan(scanRoot, processDir, []string{"unknown_kind", objects.KindMilestone, objects.KindGoal, objects.KindRequirement}))
	assert.Contains(t, scanIdx.GetDependents("GOAL-SCAN-1"), "REQ-SCAN-1")
	assert.Contains(t, scanIdx.GetReferencedObjectIDs("REQ-SCAN-1"), "GOAL-SCAN-1")
	assert.GreaterOrEqual(t, scanIdx.ReferencedIDCount(), 1)
	assert.Equal(t, filepath.Clean(scanRoot), scanIdx.ProjectRoot())
}
