// Extracted from file_transaction_coordinator.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/objects"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	// FileTransactionCoordinator provides transactional safety for multi-file operations
	// Uses a two-phase locking protocol to ensure atomicity across multiple file edits
	// Similar to graph database transactions, but for file-based storage
)

func (tx *Transaction) Commit(ctx context.Context, secCtx *pkgctx.SecurityContext) error {
	var filePaths []string
	var operations []transactionOp
	err := concurrency.RunInLockWithLogger(
		&tx.mu, locknames.LockNameTransactionCommitCheck, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if tx.committed {
				return errfmt.Errorf(ConstMiscTransactionAlreadyCommitted)
			}
			if tx.rolledBack {
				return errfmt.Errorf(ConstMiscTransactionWasRolledBack)
			}
			// Copy data for commit (release lock before I/O)
			filePaths = make([]string, len(tx.filePaths))
			copy(filePaths, tx.filePaths)
			operations = make([]transactionOp, len(tx.operations))
			copy(operations, tx.operations)
			return nil
		},
	)
	if err != nil {
		return err
	}

	// Phase 1: Acquire all locks (ordered to prevent deadlocks) (NO TRANSACTION LOCK HELD)
	timeout := 10 * time.Second
	if err := tx.adapter.coordinator.AcquireLocks(ctx, filePaths, timeout); err != nil {
		return errfmt.Newf(ConstMiscFailedToAcquireTransactionLocks).Wrap(err)
	}

	// Ensure locks are released on error
	defer func() {
		var committed bool
		logging.LogSwallowedError(concurrency.RunInLockOrLog(
			&tx.mu, locknames.LockNameTransactionCommitDeferCheck, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
			func() error {
				committed = tx.committed
				return nil
			},
		))
		if !committed {
			var _err_82737205 = tx.adapter.coordinator.ReleaseLocks(ctx)
			if _err_82737205 != nil {
				logging.Fluent(logging.GetLoggerFromProfile(

					// Phase 2: Apply all operations atomically (NO TRANSACTION LOCK HELD)
					// Use temporary files and atomic moves for true atomicity
					string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_82737205).Log()
			}
		}
	}()

	applied := make([]appliedTxOp, 0, len(operations))
	for _, op := range operations {
		switch op.opType {
		case OpCreate:
			if err := tx.adapter.storage.Create(ctx, secCtx, op.obj); err != nil {
				commitErr := errfmt.Errorf(ConstMiscFailedToCreateObjectSW, op.id, err)
				return tx.compensateApplied(ctx, secCtx, applied, commitErr)
			}
			applied = append(applied, appliedTxOp{opType: OpCreate, id: op.id})
		case OpUpdate:
			var prevObj map[string]any
			if existing, getErr := tx.adapter.storage.Read(ctx, secCtx, op.id); getErr == nil && existing != nil {
				prevObj = maps.Clone(existing)
			}
			if err := tx.adapter.storage.Update(ctx, secCtx, op.id, op.updates); err != nil {
				commitErr := errfmt.Errorf(ConstMiscFailedToUpdateObjectSW, op.id, err)
				return tx.compensateApplied(ctx, secCtx, applied, commitErr)
			}
			applied = append(applied, appliedTxOp{opType: OpUpdate, id: op.id, prevObj: prevObj})
		case OpDelete:
			var prevObj map[string]any
			if existing, getErr := tx.adapter.storage.Read(ctx, secCtx, op.id); getErr == nil && existing != nil {
				prevObj = maps.Clone(existing)
			}
			if err := tx.adapter.storage.Delete(ctx, secCtx, op.id, false); err != nil && !errors.Is(err, ErrObjectNotFound) {
				commitErr := errfmt.Errorf(ConstMiscFailedToDeleteObjectSW, op.id, err)
				return tx.compensateApplied(ctx, secCtx, applied, commitErr)
			} else if err == nil {
				applied = append(applied, appliedTxOp{opType: OpDelete, id: op.id, prevObj: prevObj})
			}
		}
	}

	// Phase 3: Release locks (transaction committed successfully) (NO TRANSACTION LOCK HELD)
	if err := tx.adapter.coordinator.ReleaseLocks(ctx); err != nil {
		// Log but don't fail - operations are already committed
		logging.LogSwallowedError(err)
	}

	// Mark as committed (re-acquire transaction lock)
	logging.LogSwallowedError(concurrency.RunInLockOrLog(
		&tx.mu, locknames.LockNameTransactionCommitMark, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			tx.committed = true
			return nil
		},
	))
	return nil
}

// compensateApplied restores operations that succeeded before a later operation failed.
// The original commit error is returned, together with any compensation failure.
func (tx *Transaction) compensateApplied(ctx context.Context, secCtx *pkgctx.SecurityContext, applied []appliedTxOp, commitErr error) error {
	cliCtx := pkgctx.WithAllowCoreObjectDelete(kernelcas.WithCommit(WithCLIOperation(ctx)))
	var compensationErrs []error
	for i := len(applied) - 1; i >= 0; i-- {
		act := applied[i]
		var err error
		switch act.opType {
		case OpCreate:
			err = tx.adapter.storage.Delete(cliCtx, secCtx, act.id, false)
			if errors.Is(err, ErrObjectNotFound) {
				err = nil
			}
		case OpUpdate:
			if act.prevObj != nil {
				restore := maps.Clone(act.prevObj)
				delete(restore, objects.FieldKeyUpdatedAt)
				delete(restore, objects.FieldKeyUpdatedBy)
				delete(restore, objects.FieldKeyCreatedAt)
				delete(restore, objects.FieldKeyCreatedBy)
				delete(restore, "cas_address")
				delete(restore, "hash")
				err = tx.adapter.storage.Update(cliCtx, secCtx, act.id, restore)
			}
		case OpDelete:
			if act.prevObj != nil {
				err = tx.adapter.storage.Create(cliCtx, secCtx, act.prevObj)
			}
		}
		if err != nil {
			compensationErrs = append(compensationErrs, errfmt.Errorf("rollback of %s %s failed: %w", act.opType, act.id, err))
		}
	}
	if len(compensationErrs) > 0 {
		return errors.Join(append([]error{commitErr}, compensationErrs...)...)
	}
	return commitErr
}

// Rollback rolls back the transaction
func (tx *Transaction) Rollback(ctx context.Context) error {
	return concurrency.RunInLockWithLogger(
		&tx.mu, locknames.LockNameFileTransactionRollback, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if tx.committed {
				return errfmt.Errorf(ConstMiscTransactionAlreadyCommitted)
			}
			var _err_82738789 = tx.adapter.coordinator.ReleaseLocks(ctx)
			if _err_82738789 != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_82738789).Log()
			}

			tx.rolledBack = true
			tx.operations = nil
			tx.filePaths = nil

			return nil
		},
	)
}

// getObjectFilePathForTransaction is a helper to get file path for an object in a transaction
// Uses the existing FileObjectStorage method but with a simplified signature for transactions
