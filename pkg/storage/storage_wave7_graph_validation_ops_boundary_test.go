package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/objectrecord"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave7RecorderStub struct {
	created []string
	updated []string
	deleted []string
}

func (r *wave7RecorderStub) RecordObjectCreated(id string) { r.created = append(r.created, id) }
func (r *wave7RecorderStub) RecordObjectUpdated(id string) { r.updated = append(r.updated, id) }
func (r *wave7RecorderStub) RecordObjectDeleted(id string) { r.deleted = append(r.deleted, id) }

type wave7ListStubStorage struct {
	mockObjectStorage
	result *QueryResult
	err    error
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave7ListStubStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

type wave7GraphConn struct {
	mockGraphConnection
	getNodeFn    func(ctx context.Context, id string, labels []string) (*provider.Node, error)
	createNodeFn func(ctx context.Context, node provider.Node) error
	updateNodeFn func(ctx context.Context, id string, updates provider.NodeUpdates) error
	deleteNodeFn func(ctx context.Context, id string, labels []string) error
	queryFn      func(ctx context.Context, query provider.Query) (*provider.QueryResult, error)
}

func (c *wave7GraphConn) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if c.getNodeFn != nil {
		return c.getNodeFn(ctx, id, labels)
	}
	return c.mockGraphConnection.GetNode(ctx, id, labels)
}

func (c *wave7GraphConn) CreateNode(ctx context.Context, node provider.Node) error {
	if c.createNodeFn != nil {
		return c.createNodeFn(ctx, node)
	}
	return c.mockGraphConnection.CreateNode(ctx, node)
}

func (c *wave7GraphConn) UpdateNode(ctx context.Context, id string, updates provider.NodeUpdates) error {
	if c.updateNodeFn != nil {
		return c.updateNodeFn(ctx, id, updates)
	}
	return c.mockGraphConnection.UpdateNode(ctx, id, updates)
}

func (c *wave7GraphConn) DeleteNode(ctx context.Context, id string, labels []string) error {
	if c.deleteNodeFn != nil {
		return c.deleteNodeFn(ctx, id, labels)
	}
	return c.mockGraphConnection.DeleteNode(ctx, id, labels)
}

func (c *wave7GraphConn) ExecuteQuery(ctx context.Context, query provider.Query) (*provider.QueryResult, error) {
	if c.queryFn != nil {
		return c.queryFn(ctx, query)
	}
	return c.mockGraphConnection.ExecuteQuery(ctx, query)
}

func newWave7GraphNode(id, kind, status string) provider.Node {
	return provider.Node{
		ID:     id,
		Labels: []string{toLabel(kind), "Entity"},
		Properties: map[string]any{
			objects.FieldKeyID:        id,
			objects.FieldKeyKind:      kind,
			objects.FieldKeyTitle:     "Title " + id,
			objects.FieldKeyStatus:    status,
			objects.FieldKeyCreatedAt: "2026-01-01T00:00:00Z",
			objects.FieldKeyCreatedBy: "ACC-SYSTEM",
			objects.FieldKeyUpdatedAt: "2026-01-02T00:00:00Z",
			objects.FieldKeyUpdatedBy: "ACC-SYSTEM",
			objects.FieldKeyMetadata:  map[string]any{"a": "1"},
		},
	}
}

func writeWave7BlockingCheckConfig(t *testing.T, dir, yamlContent string) {
	t.Helper()
	cfgPath := filepath.Join(dir, paths.ProcessInternalDir, paths.BlockingCheckConfigFile)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(yamlContent), paths.FilePerm600))
	t.Chdir(dir)
}

func TestStorageWave7GraphValOps_OperationHelper_ExecuteAndRetries(t *testing.T) {
	cfg := DefaultOperationConfig()
	require.NotNil(t, cfg.RetryConfig)
	assert.Equal(t, 3, cfg.RetryConfig.MaxAttempts)

	// Execute with default config succeeds.
	val, err := Execute(func(_ context.Context) (string, error) { return "ok", nil })
	require.NoError(t, err)
	assert.Equal(t, "ok", val)

	// ExecuteWithConfig without RetryConfig invokes operation directly.
	noRetryCfg := &OperationConfig{Timeout: time.Second, RetryConfig: nil}
	val, err = ExecuteWithConfig(noRetryCfg, func(_ context.Context) (string, error) { return "direct", nil })
	require.NoError(t, err)
	assert.Equal(t, "direct", val)

	// Retryable error recovers on attempt 3, invokes progress callback, and caps backoff at MaxDelay.
	attempts := 0
	var progress []string
	retryCfg := &OperationConfig{
		Timeout: time.Second,
		RetryConfig: &RetryConfig{
			MaxAttempts:   3,
			InitialDelay:  time.Millisecond,
			MaxDelay:      time.Millisecond,
			BackoffFactor: 4.0,
		},
		ProgressCallback: func(msg string) { progress = append(progress, msg) },
	}
	val, err = ExecuteWithConfig(retryCfg, func(_ context.Context) (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("temporary network failure")
		}
		return "recovered", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "recovered", val)
	assert.Len(t, progress, 2)

	// Non-retryable error stops immediately on attempt 1.
	nonRetryAttempts := 0
	_, err = ExecuteWithConfig(retryCfg, func(_ context.Context) (string, error) {
		nonRetryAttempts++
		return "", errors.New("fatal validation error")
	})
	require.Error(t, err)
	assert.Equal(t, 1, nonRetryAttempts)

	// Exhausted retryable errors return wrapped attempt-count error.
	_, err = ExecuteWithConfig(retryCfg, func(_ context.Context) (string, error) {
		return "", errors.New("connection timeout")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "3")
}

func TestStorageWave7GraphValOps_OperationHelper_CancelAndSimpleRetry(t *testing.T) {
	// Pre-cancelled context in executeWithRetry returns immediately.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	retryCfg := &OperationConfig{
		Timeout:     time.Second,
		RetryConfig: &RetryConfig{MaxAttempts: 3, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, BackoffFactor: 2.0},
	}
	_, err := executeWithRetry(cancelledCtx, retryCfg, func(_ context.Context) (int, error) { return 1, nil })
	require.ErrorIs(t, err, context.Canceled)

	// Context cancelled during retry backoff wait in executeWithRetry.
	waitCtx, waitCancel := context.WithCancel(context.Background())
	longCfg := &OperationConfig{
		Timeout:     time.Second,
		RetryConfig: &RetryConfig{MaxAttempts: 3, InitialDelay: 2 * time.Second, MaxDelay: 4 * time.Second, BackoffFactor: 2.0},
	}
	_, err = executeWithRetry(waitCtx, longCfg, func(_ context.Context) (int, error) {
		waitCancel()
		return 0, errors.New("deadline exceeded")
	})
	require.ErrorIs(t, err, context.Canceled)

	// ExecuteSimpleRetry: nil config + nil errorChecker success, non-retryable, pre-cancelled, nil ctx retry, cancel during wait, exhaust.
	require.NoError(t, ExecuteSimpleRetry(context.Background(), nil, func() error { return nil }, nil))
	require.Error(t, ExecuteSimpleRetry(context.Background(), retryCfg.RetryConfig, func() error { return errors.New("perm") }, nil))
	require.ErrorIs(t, ExecuteSimpleRetry(cancelledCtx, retryCfg.RetryConfig, func() error { return nil }, nil), context.Canceled)

	nilCtxTries := 0
	var nilCtx context.Context
	require.NoError(t, ExecuteSimpleRetry(nilCtx, retryCfg.RetryConfig, func() error {
		nilCtxTries++
		if nilCtxTries == 1 {
			return errors.New("connection reset")
		}
		return nil
	}, nil))
	assert.Equal(t, 2, nilCtxTries)

	sCancelCtx, sCancel := context.WithCancel(context.Background())
	err = ExecuteSimpleRetry(sCancelCtx, longCfg.RetryConfig, func() error {
		sCancel()
		return errors.New("temporary")
	}, nil)
	require.ErrorIs(t, err, context.Canceled)

	err = ExecuteSimpleRetry(context.Background(), retryCfg.RetryConfig, func() error {
		return errors.New("custom_retryable")
	}, func(e error) bool { return e != nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "3")
}

func TestStorageWave7GraphValOps_OperationHelper_ListAndErrorMatchers(t *testing.T) {
	// List & ListWithConfig + RecordObjectStateChange + isRetryableError/containsError edge cases.
	rec := &wave7RecorderStub{}
	recCtx := objectrecord.WithRecorder(context.Background(), rec)
	RecordObjectStateChange(context.Background(), OpCreate, "OBJ-NOOP")
	RecordObjectStateChange(recCtx, OpCreate, "OBJ-C")
	RecordObjectStateChange(recCtx, OpUpdate, "OBJ-U")
	RecordObjectStateChange(recCtx, OpDelete, "OBJ-D")
	assert.Equal(t, []string{"OBJ-C"}, rec.created)
	assert.Equal(t, []string{"OBJ-U"}, rec.updated)
	assert.Equal(t, []string{"OBJ-D"}, rec.deleted)

	var listMsgs []string
	stub := &wave7ListStubStorage{result: &QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}}}
	listCfg := &OperationConfig{Timeout: time.Second, ProgressCallback: func(m string) { listMsgs = append(listMsgs, m) }}
	res, err := ListWithConfig(stub, listCfg, pkgctx.NewSystemSecurityContext(), &StorageContext{}, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	require.Len(t, res.Objects, 1)
	require.Len(t, listMsgs, 1)

	res2, err := List(stub, pkgctx.NewSystemSecurityContext(), &StorageContext{}, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	require.Len(t, res2.Objects, 1)

	assert.False(t, isRetryableError(nil))
	assert.True(t, isRetryableError(context.DeadlineExceeded))
	assert.True(t, isRetryableError(context.Canceled))
	assert.True(t, containsError("TIMEOUT", "timeout"))
	assert.True(t, containsError("prefix-deadline", "deadline"))
	assert.True(t, containsError("mid-CONNECTION-end", "connection"))
	assert.False(t, containsError("hi", "longer"))
	assert.False(t, containsError("abcdef", "xyz"))
}

func TestStorageWave7GraphValOps_GraphCRUD_CreateAndReadBoundaries(t *testing.T) {
	ctx := context.Background()
	sysSec := pkgctx.NewSystemSecurityContext()
	limitedSec := pkgctx.NewSecurityContext("ACC-W7-READ", nil, []string{"read:backlog_item"})

	conn := &wave7GraphConn{}
	g := newWave1GraphStorage(conn, &wave1StubValidator{})

	// Create: missing kind, permission denied, invalid ID.
	require.Error(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyID: "GOAL-W7-1"}))
	require.Error(t, g.Create(ctx, limitedSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-1"}))
	require.Error(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "BAD-ID"}))

	// GetNode returns retryable GraphError, non-retryable GraphError, non-GraphError, and existing node.
	conn.getNodeFn = func(_ context.Context, _ string, _ []string) (*provider.Node, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"}
	}
	require.Error(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-1"}))

	conn.getNodeFn = func(_ context.Context, _ string, _ []string) (*provider.Node, error) {
		return nil, errors.New("raw lookup error")
	}
	require.Error(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-1"}))

	conn.getNodeFn = func(_ context.Context, id string, _ []string) (*provider.Node, error) {
		n := newWave7GraphNode(id, objects.KindGoal, "active")
		return &n, nil
	}
	require.ErrorIs(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-1"}), ErrObjectExists)

	// GetNode returns NodeNotFound -> allowed; test validator failure, CreateNode retryable error, and success.
	conn.getNodeFn = func(_ context.Context, _ string, _ []string) (*provider.Node, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeNodeNotFound, Message: "not found"}
	}
	gFailVal := newWave1GraphStorage(conn, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			return nil, errors.New("validator boom")
		},
	})
	setWave1MockGraph(t, false, false)
	require.Error(t, gFailVal.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-2"}))

	conn.createNodeFn = func(_ context.Context, _ provider.Node) error {
		return &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "create transient"}
	}
	require.Error(t, g.Create(ctx, sysSec, map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-W7-2"}))

	conn.createNodeFn = nil
	conn.getNodeFn = nil
	require.NoError(t, g.Create(ctx, sysSec, map[string]any{
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyID:     "GOAL-W7-3",
		objects.FieldKeyTitle:  "Wave 7 Goal",
		objects.FieldKeyStatus: "active",
	}))

	// Read: unknown ID, permission denied, retryable GetNode error, nil node, happy path.
	_, err := g.Read(ctx, sysSec, "UNKNOWN-999")
	require.Error(t, err)
	_, err = g.Read(ctx, limitedSec, "GOAL-W7-3")
	require.Error(t, err)
	got, err := g.Read(ctx, sysSec, "GOAL-W7-3")
	require.NoError(t, err)
	assert.Equal(t, "GOAL-W7-3", got[objects.FieldKeyID])
	_, err = g.Read(ctx, sysSec, "GOAL-W7-MISSING")
	require.ErrorIs(t, err, ErrObjectNotFound)

	conn.getNodeFn = func(_ context.Context, _ string, _ []string) (*provider.Node, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "read transient"}
	}
	_, err = g.Read(ctx, sysSec, "GOAL-W7-3")
	require.ErrorIs(t, err, ErrObjectNotFound)
}

func TestStorageWave7GraphValOps_GraphCRUD_UpdateMoveAndRename(t *testing.T) {
	ctx := context.Background()
	sysSec := pkgctx.NewSystemSecurityContext()
	adminSec := wave1AdminSecCtx("ACC-W7-ADMIN")
	noWriteSec := pkgctx.NewSecurityContext("ACC-W7-RO", nil, []string{"read:*"})

	conn := &wave7GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-W7-U1": newWave7GraphNode("GOAL-W7-U1", objects.KindGoal, "originated"),
				"CRIT-W7-U1": newWave7GraphNode("CRIT-W7-U1", objects.KindCriteria, "originated"),
			},
		},
	}
	conn.nodes["GOAL-W7-U1"].Properties["built_in"] = true
	g := newWave1GraphStorage(conn, &wave1StubValidator{})
	setWave1MockGraph(t, false, false)

	// Permission denied on write.
	require.Error(t, g.Update(ctx, noWriteSec, "GOAL-W7-U1", map[string]any{objects.FieldKeyTitle: "Nope"}))

	// Verification outcome authority denial on criteria status=validated by non-system user.
	t.Setenv(zqkenv.TestBypassAuth().Name(), "")
	userSec := pkgctx.NewSecurityContext("ACC-W7-USER", []string{"developer"}, []string{"read:*", "write:*"})
	require.Error(t, g.Update(ctx, userSec, "CRIT-W7-U1", map[string]any{objects.FieldKeyStatus: objects.ObjectStatusValidated}))

	// Optimistic lock mismatch and provenance violation.
	require.ErrorIs(t, g.Update(ctx, sysSec, "GOAL-W7-U1", map[string]any{
		ConstStreamExpectedUpdatedAt: "1999-01-01T00:00:00Z",
		objects.FieldKeyTitle:        "Stale",
	}), ErrVersionConflict)
	require.Error(t, g.Update(ctx, sysSec, "GOAL-W7-U1", map[string]any{
		objects.FieldKeyCreatedBy: "ACC-TAMPER",
	}))

	// Matching expected_updated_at + matching provenance + unset + map patch + status transition.
	require.NoError(t, g.Update(ctx, adminSec, "GOAL-W7-U1", map[string]any{
		ConstStreamExpectedUpdatedAt: "2026-01-02T00:00:00Z",
		objects.FieldKeyCreatedBy:    "ACC-SYSTEM",
		objects.FieldKeyID:           "IGNORED",
		objects.FieldKeyMetadata:     map[string]any{"b": "2"},
		"temp_field":                 FieldUnset,
		objects.FieldKeyStatus:       "active",
	}))

	// Break-glass update overrides created_at/updated_at/updated_by.
	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "emergency-fix"))
	require.NoError(t, g.Update(bgCtx, sysSec, "GOAL-W7-U1", map[string]any{
		objects.FieldKeyCreatedAt: "2026-01-01T01:00:00Z",
		objects.FieldKeyUpdatedAt: "2026-01-03T00:00:00Z",
		objects.FieldKeyUpdatedBy: "ACC-BG",
	}))

	// Commit UpdateNode retryable error path.
	conn.updateNodeFn = func(_ context.Context, _ string, _ provider.NodeUpdates) error {
		return &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "update transient"}
	}
	require.Error(t, g.Update(ctx, sysSec, "GOAL-W7-U1", map[string]any{objects.FieldKeyTitle: "FailUpdate"}))

	// Move: precondition error, source perm denied, target perm denied, UpdateNode error, happy path.
	cliCtx := WithCLIOperation(ctx)
	require.Error(t, g.Move(cliCtx, sysSec, "GOAL-W7-MISSING", objects.KindMilestone, false))
	srcDenied := pkgctx.NewSecurityContext("ACC-SRC", nil, []string{"read:*", "write:milestone"})
	require.Error(t, g.Move(cliCtx, srcDenied, "GOAL-W7-U1", objects.KindMilestone, false))
	dstDenied := pkgctx.NewSecurityContext("ACC-DST", nil, []string{"read:*", "write:goal"})
	require.Error(t, g.Move(cliCtx, dstDenied, "GOAL-W7-U1", objects.KindMilestone, false))
	require.Error(t, g.Move(cliCtx, sysSec, "GOAL-W7-U1", objects.KindMilestone, true))

	conn.updateNodeFn = nil
	require.NoError(t, g.Move(cliCtx, sysSec, "GOAL-W7-U1", objects.KindMilestone, true))

	// Rename is explicitly unimplemented for graph storage.
	require.Error(t, g.Rename(ctx, sysSec, "GOAL-W7-U1", "GOAL-W7-U2", true))

	// loadGraphSpecWithFallback handles unknown kind cleanly.
	assert.Nil(t, loadGraphSpecWithFallback("nonexistent_wave7_kind"))
}

func newWave7DeleteTestGraph(t *testing.T) (context.Context, context.Context, *wave7GraphConn, *GraphObjectStorage) {
	t.Helper()
	baseCtx := WithDeferAuditEvents(context.WithValue(context.Background(), "project_root", t.TempDir())) //nolint:staticcheck // matches production emitGraphDeleteAuditEvent string key lookup
	cliCtx := WithCLIOperation(baseCtx)
	conn := &wave7GraphConn{
		mockGraphConnection: mockGraphConnection{
			nodes: map[string]provider.Node{
				"GOAL-W7-D1": newWave7GraphNode("GOAL-W7-D1", objects.KindGoal, "active"),
				"GOAL-W7-D2": newWave7GraphNode("GOAL-W7-D2", objects.KindGoal, "active"),
				"BLI-W7-D1":  newWave7GraphNode("BLI-W7-D1", objects.KindBacklogItem, "active"),
			},
		},
	}
	return baseCtx, cliCtx, conn, newWave1GraphStorage(conn, &wave1StubValidator{})
}

func TestStorageWave7GraphValOps_GraphDelete_BoundariesAndUnlink(t *testing.T) {
	baseCtx, cliCtx, conn, g := newWave7DeleteTestGraph(t)
	allowCoreCtx := pkgctx.WithAllowCoreObjectDelete(cliCtx)
	sysSec := pkgctx.NewSystemSecurityContext()
	noDelSec := pkgctx.NewSecurityContext("ACC-W7-NODEL", nil, []string{"read:*", "write:*"})

	// Non-CLI denied, missing object denied, permission denied, core hard delete denied.
	require.Error(t, g.Delete(baseCtx, sysSec, "BLI-W7-D1", false))
	require.Error(t, g.Delete(cliCtx, sysSec, "BLI-W7-MISSING", false))
	require.Error(t, g.Delete(cliCtx, noDelSec, "BLI-W7-D1", false))
	require.Error(t, g.Delete(cliCtx, sysSec, "GOAL-W7-D1", false))

	// Non-cascade: findDependents retryable error, then blocking dependents without unlink.
	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "dep query timeout"}
	}
	require.Error(t, g.Delete(allowCoreCtx, sysSec, "GOAL-W7-D1", false))

	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return &provider.QueryResult{Rows: []map[string]any{{objects.FieldKeyID: "BLI-W7-D1"}}}, nil
	}
	require.Error(t, g.Delete(allowCoreCtx, sysSec, "GOAL-W7-D1", false))

	// UnlinkReferencesBeforeDelete: unlink succeeds, second query returns 0 deps, DeleteNode retryable error then success.
	unlinkCtx := WithUnlinkReferencesBeforeDelete(allowCoreCtx)
	depCalls := 0
	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		depCalls++
		if depCalls == 1 {
			return &provider.QueryResult{Rows: []map[string]any{{objects.FieldKeyID: "BLI-W7-D1"}}}, nil
		}
		return &provider.QueryResult{}, nil
	}
	conn.deleteNodeFn = func(_ context.Context, _ string, _ []string) error {
		return &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "delete transient"}
	}
	require.Error(t, g.Delete(unlinkCtx, sysSec, "GOAL-W7-D1", false))

	depCalls = 0
	conn.deleteNodeFn = nil
	require.NoError(t, g.Delete(unlinkCtx, sysSec, "GOAL-W7-D1", false))
}

func TestStorageWave7GraphValOps_GraphDelete_CascadeAndRetryable(t *testing.T) {
	_, cliCtx, conn, g := newWave7DeleteTestGraph(t)
	allowCoreCtx := pkgctx.WithAllowCoreObjectDelete(cliCtx)
	sysSec := pkgctx.NewSystemSecurityContext()

	// Cascade delete: query error, bulk detach delete error, and happy path with duplicate rows + direct deps.
	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "cascade timeout"}
	}
	require.Error(t, g.Delete(allowCoreCtx, sysSec, "GOAL-W7-D2", true))

	querySeq := 0
	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		querySeq++
		switch querySeq {
		case 1:
			return &provider.QueryResult{Rows: []map[string]any{
				{"id": "GOAL-W7-D2"},
				{"id": "BLI-W7-D1"},
				{"id": "BLI-W7-D1"},
			}}, nil
		case 2:
			return nil, errors.New("direct deps lookup failed")
		default:
			return nil, &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "detach delete timeout"}
		}
	}
	require.Error(t, g.Delete(allowCoreCtx, sysSec, "GOAL-W7-D2", true))

	querySeq = 0
	conn.queryFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		querySeq++
		if querySeq == 1 {
			return &provider.QueryResult{Rows: []map[string]any{{"id": "GOAL-W7-D2"}, {"id": "BLI-W7-D1"}}}, nil
		}
		return &provider.QueryResult{Rows: []map[string]any{{"id": "BLI-W7-D1"}}}, nil
	}
	require.NoError(t, g.Delete(kernelcas.WithCommit(allowCoreCtx), sysSec, "GOAL-W7-D2", true))

	// isGraphRetryable coverage.
	assert.True(t, isGraphRetryable(&provider.GraphError{Code: provider.ErrorCodeTimeout}))
	assert.False(t, isGraphRetryable(&provider.GraphError{Code: provider.ErrorCodeNodeNotFound}))
	assert.False(t, isGraphRetryable(errors.New("plain")))
}

func TestStorageWave7GraphValOps_FileValidation_BeforeCreationAndBlockingCheck(t *testing.T) {
	env := newWave1TestEnv(t)
	env.fos.specLoader = nil

	// Invalid title (whitespace / newline) and invalid owner_ref fail closed.
	require.Error(t, env.fos.validateObjectBeforeCreation(env.cliCtx, map[string]any{
		objects.FieldKeyID:    "GOAL-W7-V1",
		objects.FieldKeyTitle: "   ",
	}, objects.KindGoal, env.secCtx))
	require.Error(t, env.fos.validateObjectBeforeCreation(env.cliCtx, map[string]any{
		objects.FieldKeyID:    "GOAL-W7-V1",
		objects.FieldKeyTitle: "line1\nline2",
	}, objects.KindGoal, env.secCtx))
	require.Error(t, env.fos.validateObjectBeforeCreation(env.cliCtx, map[string]any{
		objects.FieldKeyID:       "GOAL-W7-V1",
		objects.FieldKeyTitle:    "Valid Title",
		objects.FieldKeyOwnerRef: "PER-COMMUNITY-TPM",
	}, objects.KindGoal, env.secCtx))

	// Validation error on draft-plane object: soft error warns and returns nil; hard Security Gate error blocks.
	env.withStubValidator(t, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			return nil, errors.New("soft schema issue")
		},
	})
	draftGoal := map[string]any{
		objects.FieldKeyID:     "GOAL-W7-V2",
		objects.FieldKeyTitle:  "Draft Goal",
		objects.FieldKeyStatus: "originated",
	}
	require.NoError(t, env.fos.validateObjectBeforeCreation(env.cliCtx, draftGoal, objects.KindGoal, env.secCtx))

	// Promote-on-create disables draft plane -> same validation error fails closed.
	promoteCtx := pkgctx.WithPromoteOnCreate(env.cliCtx)
	require.Error(t, env.fos.validateObjectBeforeCreation(promoteCtx, draftGoal, objects.KindGoal, env.secCtx))

	// Hard error ("Security Gate:") fails closed even on draft plane.
	env.withStubValidator(t, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
			return nil, errors.New("Security Gate: blocked")
		},
	})
	require.Error(t, env.fos.validateObjectBeforeCreation(env.cliCtx, draftGoal, objects.KindGoal, env.secCtx))

	// System-level blocking check listener: error (best-effort nil), >5 issues (formatted error), clean (nil).
	cfgDir := t.TempDir()
	writeWave7BlockingCheckConfig(t, cfgDir, "version: '1.0'\nsystem_level_blocking:\n  enabled: true\n  check_tiers: [1]\n  bypass_kinds:\n    - audit_event\n")
	t.Cleanup(func() { pkgctx.ClearListeners(pkgctx.StatePending) })

	// Bypassed kind skips check.
	require.NoError(t, env.fos.checkForBlockingIssuesBeforeWrite(env.cliCtx, OpCreate, objects.KindAuditEvent, "AUD-1"))

	pkgctx.ClearListeners(pkgctx.StatePending)
	pkgctx.RegisterListener(pkgctx.StatePending, func(_ context.Context, _ any) (any, error) {
		return nil, errors.New("listener failure")
	}, pkgctx.ListenerConfig{Name: "w7-err", Priority: 1, Required: true})
	require.NoError(t, env.fos.checkForBlockingIssuesBeforeWrite(env.cliCtx, OpCreate, objects.KindGoal, "GOAL-W7-BLK"))

	pkgctx.ClearListeners(pkgctx.StatePending)
	var sixIssues []pkgctx.BlockingIssue
	for i := 1; i <= 6; i++ {
		sixIssues = append(sixIssues, pkgctx.BlockingIssue{
			ObjectID:   fmt.Sprintf("BLI-%d", i),
			ObjectKind: objects.KindBacklogItem,
			Message:    "critical issue",
		})
	}
	pkgctx.RegisterListener(pkgctx.StatePending, func(_ context.Context, _ any) (any, error) {
		return &pkgctx.BlockingCheckResult{HasBlockingIssues: true, Issues: sixIssues}, nil
	}, pkgctx.ListenerConfig{Name: "w7-block", Priority: 1, Required: true})
	blkErr := env.fos.checkForBlockingIssuesBeforeWrite(env.cliCtx, OpCreate, objects.KindGoal, "GOAL-W7-BLK")
	require.Error(t, blkErr)
	assert.Contains(t, blkErr.Error(), "more blocking issues")
}

const wave7PerKindBlockingYAML = `version: "1.0"
per_kind_rules:
  goal:
    allow_non_blocking_errors: true
  milestone:
    blocking_tiers_override: [1]
`

func TestStorageWave7GraphValOps_FileValidation_SpecBlockingFilters(t *testing.T) {
	env := newWave1TestEnv(t)
	writeWave7BlockingCheckConfig(t, t.TempDir(), wave7PerKindBlockingYAML)

	// Break-glass on core kernel kind without allow-delete and empty ZQK_TEST_ROOT fails closed.
	t.Setenv(zqkenv.TestRoot().Name(), "")
	bgCtx := pkgctx.WithLifecycleBreakGlass(env.cliCtx, "test-bg")
	require.Error(t, env.fos.validateObject(bgCtx, map[string]any{
		objects.FieldKeyID:     "GOAL-W7-BG",
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyTitle:  "BG Goal",
		objects.FieldKeyStatus: "active",
	}, "", "active"))

	// Invalid spec validation on create: soft blocking rule downgraded and logged; strict required blocks.
	goalObj := map[string]any{objects.FieldKeyID: "GOAL-W7-S1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "S1", objects.FieldKeyStatus: "originated"}
	var progressStages []string
	progCtx := pkgctx.WithValidationProgress(env.cliCtx, func(stage, _ string) { progressStages = append(progressStages, stage) })
	env.withStubValidator(t, &wave1StubValidator{
		validateFn: func(_ context.Context, _ map[string]any, _ string, opts *validation.ValidationOptions) (*validation.ValidationResult, error) {
			if opts.ProgressCallback != nil {
				opts.ProgressCallback("spec", "checking")
			}
			assert.False(t, opts.IsCASBacked(objects.KindGoal, "GOAL-W7-S1"))
			if opts.IsDraftPlaneOnly("GOAL-W7-S1") {
				assert.Equal(t, "GOAL-W7-S1", objects.GetString(goalObj, objects.FieldKeyID))
			}
			return &validation.ValidationResult{
				IsValid: false,
				Errors: []validation.ValidationError{
					{Field: "description", Rule: "required", Message: "missing desc"},
				},
			}, nil
		},
	})
	require.NoError(t, env.fos.validateObject(progCtx, goalObj, objects.KindGoal, ""))
	assert.Equal(t, []string{"spec"}, progressStages)

	strictCtx := pkgctx.WithStrictCASRequiredFields(env.cliCtx)
	strictErr := env.fos.validateObject(strictCtx, goalObj, objects.KindGoal, "")
	var missingErr *RequiredFieldsMissingError
	require.ErrorAs(t, strictErr, &missingErr)
	assert.Equal(t, []string{"description"}, missingErr.Fields)
	assert.Contains(t, strictErr.Error(), "description")

	// Update blocking filter: same-status draft edit downgrades unmodified required field; modified field blocks.
	require.NoError(t, env.fos.WriteObjectToDraftPlane("GOAL-W7-S1", objects.KindGoal, []byte("id: GOAL-W7-S1\nkind: goal\nstatus: originated\n")))
	sameStatusCtx := pkgctx.WithModifiedFields(env.cliCtx, []string{"title"})
	require.NoError(t, env.fos.validateObject(sameStatusCtx, goalObj, objects.KindGoal, "originated"))
	modDescCtx := pkgctx.WithModifiedFields(env.cliCtx, []string{"description"})
	require.Error(t, env.fos.validateObject(modDescCtx, goalObj, objects.KindGoal, "originated"))
}

func TestStorageWave7GraphValOps_FileValidation_ReferenceOutcomes(t *testing.T) {
	env := newWave1TestEnv(t)
	writeWave7BlockingCheckConfig(t, t.TempDir(), wave7PerKindBlockingYAML)
	goalObj := map[string]any{objects.FieldKeyID: "GOAL-W7-R1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "R1", objects.FieldKeyStatus: "originated"}

	// Reference validation outcomes: batch mode suppresses normal ref error, still blocks cross-plane, non-blocking tier warns.
	origChecker := cacheChecker.Load()
	t.Cleanup(func() {
		if origChecker != nil {
			cacheChecker.Store(origChecker)
		} else {
			cacheChecker.Store((func(string) (string, bool))(nil))
		}
	})
	cacheChecker.Store(func(_ string) (string, bool) { return "", false })
	require.NoError(t, env.fos.resolveReferenceValidationOutcome(env.cliCtx, goalObj, objects.KindGoal, errors.New("missing ref")))
	require.Error(t, env.fos.resolveReferenceValidationOutcome(env.cliCtx, goalObj, objects.KindGoal, errors.New("cross-plane reference prohibited")))

	cacheChecker.Store((func(string) (string, bool))(nil))
	require.Error(t, env.fos.resolveReferenceValidationOutcome(env.cliCtx, goalObj, objects.KindGoal, errors.New("missing ref")))
	require.NoError(t, env.fos.resolveReferenceValidationOutcome(env.cliCtx, goalObj, objects.KindMilestone, errors.New("missing ref")))

	// validateObjectReferencesWithBatchSupport: error status skips ref checks; active status with broken ref errors.
	require.NoError(t, env.fos.validateObjectReferencesWithBatchSupport(env.cliCtx, map[string]any{
		objects.FieldKeyID:       "BLI-W7-ERR",
		objects.FieldKeyStatus:   "error",
		objects.FieldKeyGoalRefs: []any{"GOAL-DOES-NOT-EXIST"},
	}, objects.KindBacklogItem))
	require.Error(t, env.fos.validateObjectReferencesWithBatchSupport(env.cliCtx, map[string]any{
		objects.FieldKeyID:           "BLI-W7-REF",
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-DOES-NOT-EXIST"},
	}, objects.KindBacklogItem))
}
