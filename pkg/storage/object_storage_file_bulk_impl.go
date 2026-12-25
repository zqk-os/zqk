package storage

import (
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"context"
	"fmt"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

func setupBulkCacheChecker() func() {
	var original func(string) (string, bool)
	if val := cacheChecker.Load(); val != nil {
		original = val.(func(string) (string, bool))
	}
	cleanup := func() {
		if original != nil {
			cacheChecker.Store(original)
		} else {
			cacheChecker.Store((func(string) (string, bool))(nil))
		}
	}
	if original == nil && GetCacheOperationHandler() != nil {
		cacheChecker.Store(func(objectID string) (string, bool) { return "", false })
	}
	return cleanup
}

const defaultBulkChunkSize = 500

func (f *FileObjectStorage) flushBulkListingIndexes() {
	if f.projectRoot == emptyValue {
		return
	}
	q := caspkg.GetListingIndexWriteQueueForProjectRoot(f.projectRoot)
	for _, kind := range []string{objects.KindAuditEvent, objects.KindSchedulerJob} {
		if err := q.FlushKindContext(context.Background(), kind, IndexFlushAfterCreateTimeout); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func rollbackBulkTx(ctx context.Context, tx ObjectTransaction, needsRollback *bool) {
	if !*needsRollback {
		return
	}
	if err := tx.Rollback(ctx); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
	}
}

func (f *FileObjectStorage) runBulkInChunks(ctx context.Context, total int, runChunk func(chunkCtx context.Context, start, end int, result *BulkResult) error) (*BulkResult, error) {
	chunkCtx := WithBulkCreateDeferFlush(ctx)
	defer f.flushBulkListingIndexes()

	result := &BulkResult{
		TotalCount: total,
		Results:    make([]map[string]any, 0),
		Errors:     make([]BulkOperationError, 0),
	}

	cleanup := setupBulkCacheChecker()
	defer cleanup()

	for i := 0; i < total; i += defaultBulkChunkSize {
		if chunkCtx.Err() != nil {
			return result, chunkCtx.Err()
		}
		end := min(i+defaultBulkChunkSize, total)
		if err := runChunk(chunkCtx, i, end, result); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (f *FileObjectStorage) executeBulkCreateChunk(ctx context.Context, secCtx *pkgctx.SecurityContext, objList []map[string]any, start, end int, result *BulkResult) error {
	tx, err := f.BeginTransaction(ctx)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToBeginTransactionForChunkStartingAtInt, start).Wrap(err)
	}

	chunk := objList[start:end]
	chunkNeedsRollback := true
	defer rollbackBulkTx(ctx, tx, &chunkNeedsRollback)

	for j, obj := range chunk {
		kind := objects.GetString(obj, objects.FieldKeyKind)
		if kind == emptyValue {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				Index:   start + j,
				Error:   errfmt.Errorf(ConstStreamObjectMissingKindField),
				Message: fmt.Sprintf(ConstStreamObjectAtIndexIntMissingKindField, start+j),
			})
			continue
		}

		if _, err := f.ensureObjectID(ctx, obj, kind); err != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				Index:   start + j,
				Error:   err,
				Message: fmt.Sprintf(ConstStreamFailedToEnsureIdForObjectAtIndexIntVal, start+j, err),
			})
			continue
		}

		if err := tx.Create(ctx, secCtx, obj); err != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				Index:   start + j,
				Error:   err,
				Message: fmt.Sprintf(ConstStreamFailedToCreateObjectAtIndexIntVal, start+j, err),
			})
			continue
		}

		result.SuccessCount++
		if objID := objects.GetString(obj, objects.FieldKeyID); objID != emptyValue {
			result.Results = append(result.Results, map[string]any{objects.FieldKeyID: objID, objects.FieldKeyKind: kind})
		}
	}

	if err := tx.Commit(ctx); err != nil {
		chunkSuccesses := result.SuccessCount - (result.TotalCount - len(objList) + start)
		result.FailureCount += len(chunk) - chunkSuccesses
		result.SuccessCount -= chunkSuccesses
		if len(result.Results) >= chunkSuccesses {
			result.Results = result.Results[:len(result.Results)-chunkSuccesses]
		}
		for k, obj := range chunk {
			result.Errors = append(result.Errors, BulkOperationError{
				Index:   start + k,
				Error:   err,
				Message: fmt.Sprintf("chunk commit failed for object %v: %v", obj[objects.FieldKeyID], err),
			})
		}
		return nil
	}
	chunkNeedsRollback = false
	return nil
}

func (f *FileObjectStorage) executeBulkUpdateChunk(ctx context.Context, secCtx *pkgctx.SecurityContext, updates []BulkUpdateItem, start, end int, result *BulkResult) error {
	tx, err := f.BeginTransaction(ctx)
	if err != nil {
		return errfmt.Newf(ConstStreamFailedToBeginTransactionForChunkStartingAtInt, start).Wrap(err)
	}

	chunk := updates[start:end]
	chunkNeedsRollback := true
	defer rollbackBulkTx(ctx, tx, &chunkNeedsRollback)

	for j, update := range chunk {
		if err := tx.Update(ctx, secCtx, update.ID, update.Updates); err != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				ID:      update.ID,
				Index:   start + j,
				Error:   err,
				Message: fmt.Sprintf(ConstStreamFailedToUpdateObjectStrVal, update.ID, err),
			})
			continue
		}
		result.SuccessCount++
		// Store only ID to avoid memory accumulation (full object not needed for output)
		result.Results = append(result.Results, map[string]any{objects.FieldKeyID: update.ID})
	}

	if err := tx.Commit(ctx); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("CHUNK COMMIT FAILURE", err).Log()
		result.FailureCount += len(chunk) - (result.SuccessCount - (result.TotalCount - len(updates) + start))
		return nil
	}
	chunkNeedsRollback = false
	return nil
}

// BulkCreate creates multiple objects atomically using a transaction
func (f *FileObjectStorage) BulkCreate(ctx context.Context, secCtx *pkgctx.SecurityContext, objList []map[string]any) (*BulkResult, error) {
	return f.runBulkInChunks(ctx, len(objList), func(chunkCtx context.Context, start, end int, result *BulkResult) error {
		return f.executeBulkCreateChunk(chunkCtx, secCtx, objList, start, end, result)
	})
}

// BulkUpdate updates multiple objects atomically using a transaction
func (f *FileObjectStorage) BulkUpdate(ctx context.Context, secCtx *pkgctx.SecurityContext, updates []BulkUpdateItem) (*BulkResult, error) {
	return f.runBulkInChunks(ctx, len(updates), func(chunkCtx context.Context, start, end int, result *BulkResult) error {
		return f.executeBulkUpdateChunk(chunkCtx, secCtx, updates, start, end, result)
	})
}

// BulkGet retrieves multiple objects by ID
func (f *FileObjectStorage) BulkGet(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string) (*BulkResult, error) {
	result := &BulkResult{
		TotalCount: len(ids),
		Results:    make([]map[string]any, 0),
		Errors:     make([]BulkOperationError, 0),
	}

	// Process each ID (no transaction needed for reads)
	for i, id := range ids {
		obj, err := f.Read(ctx, secCtx, id)
		if err != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{
				ID:      id,
				Index:   i,
				Error:   err,
				Message: fmt.Sprintf(ConstStreamFailedToReadObjectStrVal, id, err),
			})
			// Continue processing other IDs
			continue
		}

		result.SuccessCount++
		result.Results = append(result.Results, obj)
	}

	return result, nil
}

// BulkDelete deletes multiple objects. For large/leaf sets this delegates to
// BulkDeleteOptimized (batched WAL / leaf fast path). World-class local deletes
// must not babysit N×sync round-trips.
// Critical kinds always go through Delete → kernel.cas_object_erase (never batch CAS wipe).
// TRACK: follow-up in kernel backlog
func (f *FileObjectStorage) BulkDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, ids []string, cascade bool) (*BulkResult, error) {
	if f.closed.Load() {
		return nil, ErrStorageClosed
	}
	if !IsCLIOperation(ctx, secCtx) {
		return nil, errfmt.Errorf(ConstStreamDeleteOperationsMustBePerformedThroughCli)
	}
	if len(ids) == 0 {
		return &BulkResult{TotalCount: 0, Results: []map[string]any{}, Errors: []BulkOperationError{}}, nil
	}

	if err := f.idValidator.LoadPatterns(); err != nil {
		return nil, errfmt.Newf(ErrMsgLoadIDPatterns).Wrap(err)
	}
	var critical, rest []string
	for _, id := range ids {
		kind := f.idValidator.InferKindFromID(id)
		if kind != emptyValue && IsCoreKernelKind(kind) {
			critical = append(critical, id)
			continue
		}
		rest = append(rest, id)
	}

	result := &BulkResult{
		TotalCount: len(ids),
		Results:    make([]map[string]any, 0, len(ids)),
		Errors:     []BulkOperationError{},
	}
	for _, id := range critical {
		if err := f.Delete(ctx, secCtx, id, cascade); err != nil {
			result.FailureCount++
			result.Errors = append(result.Errors, BulkOperationError{ID: id, Error: err, Message: err.Error()})
			continue
		}
		result.SuccessCount++
		result.Results = append(result.Results, map[string]any{objects.FieldKeyID: id})
	}
	if len(rest) == 0 {
		return result, nil
	}

	opt, err := f.BulkDeleteOptimized(ctx, secCtx, rest, cascade, 20)
	if err != nil {
		return nil, err
	}
	failed := make(map[string]struct{}, len(opt.Errors))
	for _, e := range opt.Errors {
		if e.ID != "" {
			failed[e.ID] = struct{}{}
		}
		result.Errors = append(result.Errors, e)
	}
	result.SuccessCount += opt.SuccessCount
	result.FailureCount += opt.FailureCount
	for _, id := range rest {
		if _, bad := failed[id]; bad {
			continue
		}
		result.Results = append(result.Results, map[string]any{objects.FieldKeyID: id})
	}
	return result, nil
}
