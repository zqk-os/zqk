package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type group08FaultStorage struct {
	*FileObjectStorage
	readErr   error
	createErr error
	updateErr error
	deleteErr error
}

func (f *group08FaultStorage) Read(ctx context.Context, secCtx *SecurityContext, id string) (map[string]any, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.FileObjectStorage.Read(ctx, secCtx, id)
}

func (f *group08FaultStorage) Create(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.FileObjectStorage.Create(ctx, secCtx, obj)
}

func (f *group08FaultStorage) Update(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	return f.FileObjectStorage.Update(ctx, secCtx, id, updates)
}

func (f *group08FaultStorage) Delete(ctx context.Context, secCtx *SecurityContext, id string, cascade bool) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.FileObjectStorage.Delete(ctx, secCtx, id, cascade)
}

type group08Notifier struct {
	progressCount   atomic.Int32
	statusCount     atomic.Int32
	errorCount      atomic.Int32
	completionCount atomic.Int32
}

func (n *group08Notifier) NotifyProgress(*Operation, int, string) error {
	n.progressCount.Add(1)
	return nil
}

func (n *group08Notifier) NotifyStatus(*Operation, OperationStatus, OperationStatus) error {
	n.statusCount.Add(1)
	return nil
}

func (n *group08Notifier) NotifyError(*Operation, error) error {
	n.errorCount.Add(1)
	return nil
}

func (n *group08Notifier) NotifyCompletion(*Operation) error {
	n.completionCount.Add(1)
	return nil
}

type group08ConflictResolver struct {
	strategy ResolutionStrategy
	err      error
}

func (r *group08ConflictResolver) ResolveConflict(context.Context, *Operation, *Conflict) (ResolutionStrategy, error) {
	return r.strategy, r.err
}

func newGroup08TestExec(t *testing.T, stor ObjectStorageProvider, resolver ConflictResolver) (*OperationExecutor, *OperationQueue, *group08Notifier) {
	t.Helper()
	notifier := &group08Notifier{}
	queue := NewOperationQueue(notifier)
	retryCfg := &RetryConfig{MaxAttempts: 2, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, BackoffFactor: 1.5}
	exec := NewOperationExecutorWithConfig(pkgctx.NewSystemContext(), stor, queue, 2, resolver, 30*time.Second, retryCfg)
	t.Cleanup(func() {
		exec.Stop()
	})
	return exec, queue, notifier
}

func newGroup08Op(opType OperationType, id, kind string, secCtx *SecurityContext) *Operation {
	ctx := WithCLIOperation(WithCLIOperation(pkgctx.WithAllowCoreObjectDelete(pkgctx.NewSystemContext())))
	return &Operation{
		ID:         "op-" + id,
		Type:       opType,
		ObjectID:   id,
		ObjectKind: kind,
		Context:    ctx,
		SecCtx:     secCtx,
		Data: map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          kind,
			objects.FieldKeyTitle:         "Title " + id,
			objects.FieldKeyDescription:   "Description " + id,
			objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		},
		Updates:  map[string]any{objects.FieldKeyTitle: "Updated " + id},
		Metadata: map[string]string{},
	}
}

func TestPlan370Group08_OperationExecutorForTest(t *testing.T) {
	var nilExec *OperationExecutor
	if nilExec.ActiveWorkersForTest() != 0 || nilExec.MaxWorkersForTest() != 0 {
		t.Fatal("expected nil executor fortest helpers to return 0")
	}

	_, fos, scUnused := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	if scUnused == nil {
		t.Fatal("nil secCtx")
	}
	exec, qUnused, cUnused := newGroup08TestExec(t, fos, nil)
	_, _ = qUnused, cUnused
	if exec.MaxWorkersForTest() != 2 {
		t.Fatalf("MaxWorkersForTest=%d, want 2", exec.MaxWorkersForTest())
	}

	orig := getOperationExecutorEventCallback()
	t.Cleanup(func() { SetOperationExecutorEventCallback(orig) })
	SetOperationExecutorEventCallback(func(context.Context, string, ObjectStorageProvider, string, string, string, int, int, int, time.Duration) {
	})
	if GetOperationExecutorEventCallbackForTest() == nil {
		t.Fatal("expected non-nil callback from GetOperationExecutorEventCallbackForTest")
	}
}

func TestPlan370Group08_PersistStatus(t *testing.T) {
	t.Parallel()
	loader := objects.NewLifecycleLoader(filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir))
	cases := []struct {
		name    string
		loader  *objects.LifecycleLoader
		kind    string
		status  string
		want    string
		wantErr bool
	}{
		{name: "empty_status_nil_loader", status: "", want: ""},
		{name: "empty_status_with_loader", loader: loader, kind: objects.KindBacklogItem, status: "", want: ""},
		{name: "nil_loader_normalizes", status: "IN_PROGRESS", want: objects.NormalizeStatus("IN_PROGRESS")},
		{name: "valid_alias", loader: loader, kind: objects.KindBacklogItem, status: "implemented", want: objects.ObjectStatusComplete},
		{name: "unknown_fails_closed", loader: loader, kind: objects.KindTechnicalDebt, status: "accepted", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := canonicalizePersistedLifecycleStatus(tc.loader, tc.kind, tc.status)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Fatalf("got=%q, want=%q", got, tc.want)
			}
		})
	}
}

func TestPlan370Group08_PrivilegedWriterRole(t *testing.T) {
	if (*FileObjectStorage)(nil).ownsWriteBehind() {
		t.Fatal("nil FileObjectStorage must not own write-behind")
	}
	t.Setenv(zqkenv.IsDaemon().Name(), "")
	setPrivilegedWriterCommandArgs(t, []string{"zqk", "object", "daemon"})

	empty := &FileObjectStorage{}
	if err := empty.RefuseWriteBehindIfPrivilegedWriterRole(); err != nil {
		t.Fatalf("empty storage must pass: %v", err)
	}
	withWB := &FileObjectStorage{}
	withWB.storeWriteBuffer(&ObjectWriteBuffer{})
	if err := withWB.RefuseWriteBehindIfPrivilegedWriterRole(); err == nil {
		t.Fatal("expected RefuseWriteBehindIfPrivilegedWriterRole to fail when writeBuffer is set")
	}

	setPrivilegedWriterCommandArgs(t, []string{"zqk", "object", "list"})
	if err := withWB.RefuseWriteBehindIfPrivilegedWriterRole(); err != nil {
		t.Fatalf("non-daemon argv must pass: %v", err)
	}
}

func TestPlan370Group08_QueueShutdownCoordinatorForTest(t *testing.T) {
	orig := getQueueShutdownEventCallback()
	t.Cleanup(func() { SetQueueShutdownEventCallback(orig) })
	SetQueueShutdownEventCallback(func(context.Context, string, string, int64, bool, time.Duration, error) {})
	if GetQueueShutdownEventCallbackForTest() == nil {
		t.Fatal("expected non-nil queue shutdown callback")
	}

	(*QueueShutdownCoordinator)(nil).SetTestOverrideForTest(true)
	coord := NewQueueShutdownCoordinatorForTest(nil, false)
	if coord.RegisteredQueueCountForTest() != 0 {
		t.Fatalf("RegisteredQueueCountForTest=%d, want 0", coord.RegisteredQueueCountForTest())
	}
	coord.SetTestOverrideForTest(true)
	if !coord.testOverride {
		t.Fatal("expected testOverride=true")
	}
	coord2 := NewQueueShutdownCoordinatorForTest(DefaultShutdownConfig(), true)
	if coord2 == nil {
		t.Fatal("expected non-nil coordinator with explicit config")
	}
}

func TestPlan370Group08_OperationExecutorShutdown(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	exec, queue, cUnused := newGroup08TestExec(t, fos, nil)
	if cUnused == nil {
		t.Fatal("nil cache")
	}

	if exec.GetName() != ConstMiscOperationExecutor || !exec.IsCritical() {
		t.Fatalf("unexpected GetName=%q or IsCritical=%v", exec.GetName(), exec.IsCritical())
	}
	if !exec.IsDrained() {
		t.Fatal("expected new executor to be drained")
	}

	op1 := newGroup08Op(OperationCreate, "BLI-SD-1", objects.KindBacklogItem, secCtx)
	op1.Status = StatusPending
	op2 := newGroup08Op(OperationCreate, "BLI-SD-2", objects.KindBacklogItem, secCtx)
	op2.Status = StatusRetrying
	queue.mu.Lock()
	queue.operations = append(queue.operations, op1, op2)
	queue.mu.Unlock()
	if exec.GetPendingCount() != 2 || exec.IsDrained() {
		t.Fatalf("pending=%d drained=%v, want 2/false", exec.GetPendingCount(), exec.IsDrained())
	}

	exec.activeWorkers.Store(1)
	if exec.IsDrained() {
		t.Fatal("expected IsDrained=false while activeWorkers > 0")
	}
	exec.activeWorkers.Store(0)
	for queue.Dequeue() != nil {
	}

	if err := exec.Drain(pkgctx.NewSystemContext()); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	exec.wgManager.Add(ConstMiscOperationExecutorWorkers, 1)
	canceledCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	cancel()
	err := exec.Drain(canceledCtx)
	exec.wgManager.Done(ConstMiscOperationExecutorWorkers)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Drain(canceled)=%v, want context.Canceled", err)
	}
}

func TestPlan370Group08_OperationExecutorCreateWithCache(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	ctx := pkgctx.NewSystemContext()
	fault := &group08FaultStorage{FileObjectStorage: fos}
	exec, _, notifier := newGroup08TestExec(t, fault, nil)

	op := newGroup08Op(OperationCreate, "BLI-CWC-1", objects.KindBacklogItem, secCtx)
	if err := exec.executeCreateWithCache(ctx, op); err != nil {
		t.Fatalf("executeCreateWithCache failed: %v", err)
	}
	if notifier.progressCount.Load() == 0 {
		t.Fatal("expected progress notifications")
	}
	if err := exec.executeCreateWithCache(ctx, op); err == nil {
		t.Fatal("expected error creating existing object")
	}

	fault.readErr = errors.New("boom read")
	if err := exec.executeCreateWithCache(ctx, newGroup08Op(OperationCreate, "BLI-CWC-2", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected read error")
	}
	fault.readErr = nil
	fault.createErr = errors.New("boom create")
	if err := exec.executeCreateWithCache(ctx, newGroup08Op(OperationCreate, "BLI-CWC-3", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected create error")
	}
}

func TestPlan370Group08_OperationExecutorCreateLegacy(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	fault := &group08FaultStorage{FileObjectStorage: fos}
	resolver := &group08ConflictResolver{}
	exec, qUnused, cUnused := newGroup08TestExec(t, fault, resolver)
	_, _ = qUnused, cUnused

	op := newGroup08Op(OperationCreate, "BLI-CL-1", objects.KindBacklogItem, secCtx)
	if err := exec.executeCreate(op); err != nil {
		t.Fatalf("executeCreate failed: %v", err)
	}

	cases := []struct {
		name     string
		strategy ResolutionStrategy
		resErr   error
		wantErr  bool
	}{
		{name: "skip", strategy: StrategySkip, wantErr: false},
		{name: "reject", strategy: StrategyReject, wantErr: true},
		{name: "merge", strategy: StrategyMerge, wantErr: false},
		{name: "default", strategy: StrategyQueue, wantErr: true},
		{name: "resolver_err", resErr: errors.New("resolve fail"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver.strategy, resolver.err = tc.strategy, tc.resErr
			dup := newGroup08Op(OperationCreate, "BLI-CL-1", objects.KindBacklogItem, secCtx)
			err := exec.executeCreate(dup)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
	exec.conflictResolver = nil
	if err := exec.executeCreate(newGroup08Op(OperationCreate, "BLI-CL-1", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected error without resolver")
	}
	fault.createErr = errors.New("create fail")
	if err := exec.executeCreate(newGroup08Op(OperationCreate, "BLI-CL-2", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected create error")
	}
}

func newGroup08FaultExec(t *testing.T, resolver ConflictResolver) (*OperationExecutor, *group08FaultStorage, *pkgctx.SecurityContext) {
	t.Helper()
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	fault := &group08FaultStorage{FileObjectStorage: fos}
	exec, qUnused, cUnused := newGroup08TestExec(t, fault, resolver)
	_, _ = qUnused, cUnused
	return exec, fault, secCtx
}

func TestPlan370Group08_OperationExecutorUpdateWithCache(t *testing.T) {
	exec, fault, secCtx := newGroup08FaultExec(t, nil)
	fos := fault.FileObjectStorage
	_ = fos
	ctx := pkgctx.NewSystemContext()

	op := newGroup08Op(OperationUpdate, "BLI-UWC-1", objects.KindBacklogItem, secCtx)
	if err := exec.executeUpdateWithCache(ctx, op); err == nil {
		t.Fatal("expected read error for missing object")
	}

	if err := fault.Create(ctx, secCtx, op.Data); err != nil {
		t.Fatal(err)
	}
	op.Metadata[opMetadataExpectedUpdated] = "stale-ts"
	if err := exec.executeUpdateWithCache(ctx, op); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("err=%v, want ErrVersionConflict", err)
	}

	delete(op.Metadata, opMetadataExpectedUpdated)
	fault.updateErr = errors.New("update boom")
	if err := exec.executeUpdateWithCache(ctx, op); err == nil {
		t.Fatal("expected update error")
	}

	fault.updateErr = nil
	if err := exec.executeUpdateWithCache(ctx, op); err != nil {
		t.Fatalf("executeUpdateWithCache failed: %v", err)
	}
}

func TestPlan370Group08_OperationExecutorUpdateLegacy(t *testing.T) {
	resolver := &group08ConflictResolver{}
	exec, fault, secCtx := newGroup08FaultExec(t, resolver)
	_ = secCtx
	_ = fault
	ctx := pkgctx.NewSystemContext()
	if ctx == nil {
		t.Fatal("nil ctx")
	}

	op := newGroup08Op(OperationUpdate, "BLI-UL-1", objects.KindBacklogItem, secCtx)
	if err := exec.executeUpdate(op); err == nil {
		t.Fatal("expected read error")
	}
	if err := fault.Create(ctx, secCtx, op.Data); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		strategy ResolutionStrategy
		resErr   error
		wantErr  bool
	}{
		{name: "retry", strategy: StrategyRetry, wantErr: false},
		{name: "reject", strategy: StrategyReject, wantErr: true},
		{name: "default", strategy: StrategySkip, wantErr: true},
		{name: "resolver_err", resErr: errors.New("resolve err"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver.strategy, resolver.err = tc.strategy, tc.resErr
			uop := newGroup08Op(OperationUpdate, "BLI-UL-1", objects.KindBacklogItem, secCtx)
			uop.Metadata[opMetadataExpectedUpdated] = "stale"
			err := exec.executeUpdate(uop)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
	exec.conflictResolver = nil
	uop := newGroup08Op(OperationUpdate, "BLI-UL-1", objects.KindBacklogItem, secCtx)
	uop.Metadata[opMetadataExpectedUpdated] = "stale"
	if err := exec.executeUpdate(uop); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("err=%v, want ErrVersionConflict", err)
	}
	fault.updateErr = errors.New("update err")
	if err := exec.executeUpdate(newGroup08Op(OperationUpdate, "BLI-UL-1", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected update error")
	}
}

func TestPlan370Group08_OperationExecutorDeletePaths(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	ctx := WithCLIOperation(WithCLIOperation(pkgctx.WithAllowCoreObjectDelete(pkgctx.NewSystemContext())))
	fault := &group08FaultStorage{FileObjectStorage: fos}
	exec, qUnused, cUnused := newGroup08TestExec(t, fault, nil)
	_, _ = qUnused, cUnused

	missing := newGroup08Op(OperationDelete, "BLI-DEL-MISS", objects.KindBacklogItem, secCtx)
	if err := exec.executeDeleteWithCache(ctx, missing); err != nil {
		t.Fatalf("expected idempotent delete with cache: %v", err)
	}
	if err := exec.executeDelete(missing); err != nil {
		t.Fatalf("expected idempotent legacy delete: %v", err)
	}

	fault.readErr = errors.New("read boom")
	if err := exec.executeDeleteWithCache(ctx, missing); err == nil {
		t.Fatal("expected read error in executeDeleteWithCache")
	}
	if err := exec.executeDelete(missing); err == nil {
		t.Fatal("expected read error in executeDelete")
	}
	fault.readErr = nil

	op1 := newGroup08Op(OperationDelete, "BLI-DEL-1", objects.KindBacklogItem, secCtx)
	op2 := newGroup08Op(OperationDelete, "BLI-DEL-2", objects.KindBacklogItem, secCtx)
	if err := fos.Create(ctx, secCtx, op1.Data); err != nil {
		t.Fatal(err)
	}
	if err := fos.Create(ctx, secCtx, op2.Data); err != nil {
		t.Fatal(err)
	}

	fault.deleteErr = errors.New("delete boom")
	if err := exec.executeDeleteWithCache(ctx, op1); err == nil {
		t.Fatal("expected delete error in executeDeleteWithCache")
	}
	if err := exec.executeDelete(op2); err == nil {
		t.Fatal("expected delete error in executeDelete")
	}
	fault.deleteErr = nil
	op1.Metadata[opMetadataCascade] = opMetadataBoolTrue
	if err := exec.executeDeleteWithCache(op1.Context, op1); err != nil {
		t.Fatalf("executeDeleteWithCache failed: %v", err)
	}
	if err := exec.executeDelete(op2); err != nil {
		t.Fatalf("executeDelete failed: %v", err)
	}
}

func TestPlan370Group08_OperationExecutorMiscAndRetry(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	ctx := pkgctx.NewSystemContext()
	exec, _, notifier := newGroup08TestExec(t, fos, nil)

	if exec.GetConsistencyStatus() == nil {
		t.Fatal("expected non-nil consistency status")
	}
	if err := exec.executeOperationOnce(ctx, newGroup08Op(OperationCascadeNullify, "BLI-C1", objects.KindBacklogItem, secCtx)); err != nil {
		t.Fatalf("cascade nullify err=%v", err)
	}
	if err := exec.executeOperationOnce(ctx, newGroup08Op(OperationCascadeSetNull, "BLI-C2", objects.KindBacklogItem, secCtx)); err != nil {
		t.Fatalf("cascade set null err=%v", err)
	}
	if err := exec.executeOperationWithTimeout(newGroup08Op("unknown_op", "BLI-U1", objects.KindBacklogItem, secCtx)); err == nil {
		t.Fatal("expected error for unknown operation")
	}

	var calls atomic.Int32
	err := exec.executeWithRetry(ctx, newGroup08Op(OperationUpdate, "BLI-R1", objects.KindBacklogItem, secCtx), func() error {
		if calls.Add(1) == 1 {
			return ErrVersionConflict
		}
		return nil
	})
	if err != nil || calls.Load() != 2 || notifier.progressCount.Load() == 0 {
		t.Fatalf("retry failed: err=%v calls=%d progress=%d", err, calls.Load(), notifier.progressCount.Load())
	}

	hm, opID := exec.registerDeferredOperation(newGroup08Op(OperationCreate, "bad/id", "bad_kind", secCtx), "create")
	exec.completeDeferredOperation(hm, "bad/id", opID)
	exec.completeDeferredOperation(hm, "nonexistent", "missing-op-id")
}

func TestPlan370Group08_OperationExecutorWorkers(t *testing.T) {
	testRoot, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	exec, queue, notifier := newGroup08TestExec(t, fos, nil)
	exec.SetProjectRoot(testRoot)

	var cbCount atomic.Int32
	orig := getOperationExecutorEventCallback()
	t.Cleanup(func() { SetOperationExecutorEventCallback(orig) })
	SetOperationExecutorEventCallback(func(context.Context, string, ObjectStorageProvider, string, string, string, int, int, int, time.Duration) {
		cbCount.Add(1)
	})

	exec.wakeWorkerIfNeeded() // empty queue -> early return
	exec.activeWorkers.Store(2)
	exec.wakeWorkerIfNeeded() // at maxWorkers -> early return
	exec.activeWorkers.Store(0)
	exec.stopping.Store(true)
	exec.wakeWorkerIfNeeded() // stopping -> early return

	opFailRetry := newGroup08Op("unknown_op", "BLI-W1", objects.KindBacklogItem, secCtx)
	opFailRetry.MaxRetries = 1
	if exec.processWorkerOperation(opFailRetry) {
		t.Fatal("expected retryable failure to return false")
	}
	if opFailRetry.GetStatus() != StatusRetrying || notifier.errorCount.Load() == 0 {
		t.Fatalf("status=%s errors=%d", opFailRetry.GetStatus(), notifier.errorCount.Load())
	}
	for queue.Dequeue() != nil {
	}

	opFailFinal := newGroup08Op("unknown_op", "BLI-W2", objects.KindBacklogItem, secCtx)
	if exec.processWorkerOperation(opFailFinal) {
		t.Fatal("expected non-retryable failure to return false")
	}
	if opFailFinal.GetStatus() != StatusFailed {
		t.Fatalf("status=%s, want failed", opFailFinal.GetStatus())
	}

	opOK := newGroup08Op(OperationCreate, "BLI-W3", objects.KindBacklogItem, secCtx)
	if !exec.processWorkerOperation(opOK) || opOK.GetStatus() != StatusCompleted || notifier.completionCount.Load() == 0 {
		t.Fatalf("expected completed operation, status=%s", opOK.GetStatus())
	}

	if exec.handleWorkerIdleShutdown(0, time.Now(), time.Now(), 1, 0) {
		t.Fatal("expected recent idleStartTime not to trigger shutdown")
	}
	if !exec.handleWorkerIdleShutdown(0, time.Now(), time.Now().Add(-operationExecutorIdleTimeout-time.Second), 1, 0) {
		t.Fatal("expected expired idleStartTime to trigger shutdown")
	}
	if cbCount.Load() == 0 {
		t.Fatal("expected lifecycle callback invocation")
	}

	exec.cancel()
	if exec.waitWorkerPollInterval() {
		t.Fatal("expected waitWorkerPollInterval to return false on canceled context")
	}
}
