package provider

import (
	"sync"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
)

// BaseConnection provides shared connection state management that can be embedded
// by provider implementations. It handles transaction state tracking and reset logic.
type BaseConnection struct {
	mu     sync.RWMutex
	openTx GraphTransaction
}

func (bc *BaseConnection) runInLock(lockName string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		&bc.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (bc *BaseConnection) runInRLock(lockName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		&bc.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (bc *BaseConnection) clearOpenTx(lockName string) {
	bc.runInLock(lockName, func() {
		bc.openTx = nil
	})
}

// HasOpenTransaction checks if there's an open transaction
func (bc *BaseConnection) HasOpenTransaction() bool {
	var hasTx bool
	bc.runInRLock(LockNameBaseConnectionHasTx, func() {
		hasTx = bc.openTx != nil
	})
	return hasTx
}

// GetOpenTransaction returns the open transaction if any
func (bc *BaseConnection) GetOpenTransaction() GraphTransaction {
	var tx GraphTransaction
	bc.runInRLock(LockNameBaseConnectionGetTx, func() {
		tx = bc.openTx
	})
	return tx
}

// SetOpenTransaction sets the open transaction
func (bc *BaseConnection) SetOpenTransaction(tx GraphTransaction) {
	bc.runInLock(LockNameBaseConnectionSetTx, func() {
		bc.openTx = tx
	})
}

// Reset resets the connection state (called when returning to pool)
func (bc *BaseConnection) Reset() {
	bc.clearOpenTx(LockNameBaseConnectionReset)
}

// ClearTransaction clears the transaction reference (called after commit/rollback)
func (bc *BaseConnection) ClearTransaction() {
	bc.clearOpenTx(LockNameBaseConnectionClearTx)
}
