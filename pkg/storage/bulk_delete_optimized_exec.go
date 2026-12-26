// Extracted from bulk_delete_optimized.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"fmt"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/when"
)

func (f *FileObjectStorage) BulkDeleteOptimized(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	ids []string,
	cascade bool,
	maxWorkers int,
) (*BulkDeleteResult, error) {
	if f.closed.Load() {
		return nil, ErrStorageClosed
	}
	if !IsCLIOperation(ctx, secCtx) {
		return nil, errfmt.Errorf(ErrMsgDeleteRequiresCLI)
	}

	// Defer audit events so we can bulk-create them at the end (avoids N single creates)
	ctx = WithDeferAuditEvents(ctx)

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	startTime := time.Now()
	graph := NewDependencyGraph()
	allLeafNodes, leafKinds := f.detectAllLeafNodeBatch(ids, graph, logger)

	deletionOrder, err := f.buildBulkDeleteOrder(ctx, secCtx, ids, cascade, allLeafNodes, leafKinds, graph, logger)
	if err != nil {
		return nil, err
	}
	StorageLog(logger).Info(LogEventStorageBulkDeleteOrderDeterminedInfo).
		Int("total_objects", len(deletionOrder)).
		Int("leaf_nodes", len(ids)-len(deletionOrder)).
		Log()

	if allLeafNodes {
		return f.executeBulkDeleteLeafFastPath(ctx, secCtx, deletionOrder, cascade, len(ids), startTime, logger)
	}
	return f.executeBulkDeleteWithWorkers(ctx, secCtx, deletionOrder, cascade, maxWorkers, len(ids), startTime, logger)
}

func (f *FileObjectStorage) detectAllLeafNodeBatch(ids []string, graph *DependencyGraph, logger logging.Logger) (bool, map[string]bool) {
	leafKinds := make(map[string]bool)
	if f.idValidator == nil {
		return false, leafKinds
	}
	if err := f.idValidator.LoadPatterns(); err != nil {
		StorageLog(logger).Warn(LogEventStorageBulkDeleteIDPatternsFailedFullGraphWarn).WithError(err).Log()
		return false, leafKinds
	}
	sampleSize := 10
	if len(ids) < sampleSize {
		sampleSize = len(ids)
	}
	if !f.collectLeafKindsInRange(ids[:sampleSize], graph, leafKinds) {
		return false, leafKinds
	}
	if len(ids) > sampleSize && !f.collectLeafKindsInRange(ids[sampleSize:], graph, leafKinds) {
		return false, leafKinds
	}
	return true, leafKinds
}

func (f *FileObjectStorage) collectLeafKindsInRange(ids []string, graph *DependencyGraph, leafKinds map[string]bool) bool {
	for _, id := range ids {
		kind := f.idValidator.InferKindFromID(id)
		if kind == emptyValue || !graph.IsLeafNode(kind) {
			return false
		}
		leafKinds[kind] = true
	}
	return true
}

func (f *FileObjectStorage) buildBulkDeleteOrder(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	ids []string,
	cascade, allLeafNodes bool,
	leafKinds map[string]bool,
	graph *DependencyGraph,
	logger logging.Logger,
) ([]string, error) {
	if allLeafNodes {
		kindList := make([]string, 0, len(leafKinds))
		for k := range leafKinds {
			kindList = append(kindList, k)
		}
		StorageLog(logger).Debug(LogEventStorageBulkDeleteSkipGraphAllLeavesDebug).
			ObjectCount(len(ids)).
			KindsSummary(fmt.Sprintf("%v", kindList)).
			Log()
		return ids, nil
	}

	StorageLog(logger).Info(LogEventStorageBulkDeleteBuildingGraphInfo).ObjectCount(len(ids)).Log()
	deleting := make(map[string]bool, len(ids))
	for _, id := range ids {
		deleting[id] = true
	}
	orphaned := make(map[string][]string)

	for _, id := range ids {
		if err := f.addBulkDeleteNode(ctx, secCtx, id, graph, deleting, orphaned, logger); err != nil {
			return nil, err
		}
	}

	if len(orphaned) > 0 && !cascade {
		if err := f.resolveBulkOrphansOrRefuse(ctx, secCtx, orphaned, deleting); err != nil {
			return nil, err
		}
	}

	deletionOrder, gerr := graph.GetDeletionOrder(ids)
	if gerr != nil {
		StorageLog(logger).Error(LogEventStorageBulkDeleteGetOrderFailedErr, gerr).Log()
		return ids, nil
	}
	return deletionOrder, nil
}

func (f *FileObjectStorage) readBulkDeleteTarget(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, bool) {
	obj, err := f.Read(ctx, secCtx, id)
	if err != nil {
		return nil, false
	}
	return obj, true
}

func (f *FileObjectStorage) addBulkDeleteNode(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	id string,
	graph *DependencyGraph,
	deleting map[string]bool,
	orphaned map[string][]string,
	logger logging.Logger,
) error {
	obj, ok := f.readBulkDeleteTarget(ctx, secCtx, id)
	if !ok {
		return nil
	}
	kind, _ := obj[objects.FieldKeyKind].(string)
	if kind == emptyValue {
		return nil
	}
	if err := graph.AddNode(id, kind); err != nil {
		StorageLog(logger).Warn(LogEventStorageBulkDeleteAddNodeFailedWarn).
			ObjectID(id).
			WithError(err).
			Log()
		return nil
	}
	if graph.IsLeafNode(kind) {
		return nil
	}
	dependents, err := f.findDependents(ctx, id, kind)
	if err != nil {
		return errfmt.Errorf("bulk delete refused: cannot determine dependents of %s (%s): %v", id, kind, err)
	}
	for _, dependentID := range dependents {
		if deleting[dependentID] {
			if err := graph.AddDependency(dependentID, id); err != nil {
				StorageLog(logger).Warn(LogEventStorageBulkDeleteAddDependencyFailedWarn).
					ObjectID(id).
					WithError(err).
					Log()
			}
			continue
		}
		orphaned[id] = append(orphaned[id], dependentID)
	}
	return nil
}

func (f *FileObjectStorage) executeBulkDeleteLeafFastPath(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	deletionOrder []string,
	cascade bool,
	totalIDs int,
	startTime time.Time,
	logger logging.Logger,
) (*BulkDeleteResult, error) {
	result := &BulkDeleteResult{
		TotalCount:    totalIDs,
		Errors:        make([]BulkOperationError, 0),
		DeletionOrder: deletionOrder,
	}
	idToKind := make(map[string]string, len(deletionOrder))
	for _, id := range deletionOrder {
		if f.idValidator != nil {
			if kind := f.idValidator.InferKindFromID(id); kind != emptyValue {
				idToKind[id] = kind
			}
		}
	}

	tx, txErr := f.BeginTransaction(ctx)
	if txErr != nil {
		return nil, errfmt.Newf(ErrMsgBeginTxBulkDelete).Wrap(txErr)
	}
	fileTx, ok := tx.(*FileObjectTransaction)
	if !ok {
		if rerr := tx.Rollback(ctx); rerr != nil {
			StorageLog(logger).Error(LogEventStorageBulkDeleteRollbackFailedErr, rerr).Log()
		}
		return nil, errfmt.Errorf(ErrMsgBulkDeleteReqFileObjTx)
	}

	const batchSize = 1000
	for i, id := range deletionOrder {
		if err := enqueueBulkLeafDelete(ctx, secCtx, tx, fileTx, id, idToKind[id], cascade); err != nil {
			if rerr := tx.Rollback(ctx); rerr != nil {
				StorageLog(logger).Error(LogEventStorageBulkDeleteRollbackFailedErr, rerr).Log()
			}
			return nil, err
		}
		if (i+1)%batchSize == 0 {
			if err := tx.Commit(ctx); err != nil {
				return nil, errfmt.Newf(ErrMsgBulkDeleteCommit).Wrap(err)
			}
			tx, txErr = f.BeginTransaction(ctx)
			if txErr != nil {
				return nil, errfmt.Newf(ErrMsgBeginTxBulkDelete).Wrap(txErr)
			}
			fileTx = tx.(*FileObjectTransaction)
		}
	}
	if len(deletionOrder)%batchSize != 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, errfmt.Newf(ErrMsgBulkDeleteCommit).Wrap(err)
		}
	}

	result.SuccessCount = len(deletionOrder)
	result.Duration = time.Since(startTime)
	StorageLog(logger).Info(LogEventStorageBulkDeleteCompletedFastLeafInfo).
		Int("success", result.SuccessCount).
		Int("failed", result.FailureCount).
		String("duration", result.Duration.String()).
		Log()
	FlushPendingAuditEvents(ctx, f.projectRoot, f, secCtx)
	return result, nil
}

func enqueueBulkLeafDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, tx ObjectTransaction, fileTx *FileObjectTransaction, id, kind string, cascade bool) error {
	var err error
	if kind != emptyValue {
		err = fileTx.DeleteByIDAndKind(ctx, id, kind)
	} else {
		err = tx.Delete(ctx, secCtx, id, cascade)
	}
	if err != nil {
		return errfmt.Errorf(ErrMsgBulkDeleteEnqueue, id, err)
	}
	return nil
}

type bulkDeleteJob struct {
	id  string
	idx int
}

type bulkDeleteWorkerOutcome struct {
	success bool
	err     error
	job     bulkDeleteJob
}

func (f *FileObjectStorage) executeBulkDeleteWithWorkers(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	deletionOrder []string,
	cascade bool,
	maxWorkers, totalIDs int,
	startTime time.Time,
	logger logging.Logger,
) (*BulkDeleteResult, error) {
	if maxWorkers <= 0 {
		maxWorkers = 10
	}
	if maxWorkers > len(deletionOrder) {
		maxWorkers = len(deletionOrder)
	}
	result := &BulkDeleteResult{
		TotalCount:    totalIDs,
		Errors:        make([]BulkOperationError, 0),
		DeletionOrder: deletionOrder,
	}

	tx, err := f.BeginTransaction(ctx)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgBeginTx).Wrap(err)
	}
	needsRollback := true
	defer func() {
		if needsRollback {
			if rerr := tx.Rollback(ctx); rerr != nil {
				StorageLog(logger).Error(LogEventStorageBulkDeleteRollbackFailedErr, rerr).Log()
			}
		}
	}()

	jobs := make(chan bulkDeleteJob, len(deletionOrder))
	results := make(chan bulkDeleteWorkerOutcome, len(deletionOrder))
	runBulkDeleteWorkerPool(ctx, secCtx, tx, cascade, maxWorkers, deletionOrder, jobs, results)

	for res := range results {
		when.When(func() bool { return res.success }).Then(func() {
			result.SuccessCount++
		}).OrElse(func() {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				ID:      res.job.id,
				Index:   res.job.idx,
				Error:   res.err,
				Message: fmt.Sprintf(ErrMsgDeleteObjFail, res.job.id, res.err),
			})
		}).Run()
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, errfmt.Newf(ErrMsgCommitBulkDelTx).Wrap(err)
	}
	needsRollback = false
	result.Duration = time.Since(startTime)

	StorageLog(logger).Info(LogEventStorageBulkDeleteCompletedInfo).
		Int("success", result.SuccessCount).
		Int("failed", result.FailureCount).
		String("duration", result.Duration.String()).
		Log()
	FlushPendingAuditEvents(ctx, f.projectRoot, f, secCtx)
	return result, nil
}

func runBulkDeleteWorkerPool(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	tx ObjectTransaction,
	cascade bool,
	maxWorkers int,
	deletionOrder []string,
	jobs chan bulkDeleteJob,
	results chan bulkDeleteWorkerOutcome,
) {
	var wg sync.WaitGroup
	for i := 0; i < maxWorkers; i++ {
		workerID := i
		goroutinelabels.NewGoroutine(fmt.Sprintf(FmtBulkDeleteWorkerName, workerID), fmt.Sprintf(FmtBulkDeleteWorkerDesc, workerID, maxWorkers)).
			WithWaitGroup(&wg).
			StartWithContext(ctx, func(ctx context.Context) error {
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case job, ok := <-jobs:
						if !ok {
							return nil
						}
						err := tx.Delete(ctx, secCtx, job.id, cascade)
						select {
						case results <- bulkDeleteWorkerOutcome{success: err == nil, err: err, job: job}:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
				}
			})
	}

	goroutinelabels.NewGoroutine(DescBulkDeleteJobSender, DescSendDelJobsWorkers).
		WithCleanup(func() {
			close(jobs)
		}).
		StartSimple(func() {
			for i, id := range deletionOrder {
				select {
				case <-ctx.Done():
					return
				case jobs <- bulkDeleteJob{id: id, idx: i}:
				}
			}
		})

	// Use StartSimple so results is always closed after wg.Wait() even when ctx
	// is already cancelled before this goroutine reaches runBuilderTask.
	goroutinelabels.NewGoroutine(DescBulkDeleteResCollector, DescCollectDelRes).
		WithCleanup(func() {
			close(results)
		}).
		StartSimple(func() {
			wg.Wait()
		})
}

// BulkDeleteResult contains detailed results of an optimized bulk delete operation
type BulkDeleteResult struct {
	TotalCount    int
	SuccessCount  int
	FailureCount  int
	Errors        []BulkOperationError
	DeletionOrder []string
	Duration      time.Duration
}
