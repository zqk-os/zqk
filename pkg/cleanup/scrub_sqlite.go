// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"database/sql"
	"errors"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// ErrSQLiteBusy is returned when BEGIN IMMEDIATE fails under busy_timeout=0.
// Callers must defer the scrub rather than force-unlink shared state databases.
var ErrSQLiteBusy = errors.New("sqlite busy, deferring scrub")

const (
	pragmaBusyTimeoutZero = "PRAGMA busy_timeout = 0"
	beginImmediate        = "BEGIN IMMEDIATE"
	sqlRollback           = "ROLLBACK"
	sqlCommit             = "COMMIT"
	pragmaWalCheckpoint   = "PRAGMA wal_checkpoint(TRUNCATE)"
	sqlVacuum             = "VACUUM"
)

// ScrubSQLiteIfUnlocked runs deleteStmts inside a non-blocking write transaction.
// Uses busy_timeout=0 + BEGIN IMMEDIATE so a locked Electron/daemon DB fails
// immediately; callers must defer rather than rm shared state.vscdb files.
// Spec: docs/specs/vendor-data-purge.md Gate 4B.
func ScrubSQLiteIfUnlocked(ctx context.Context, db *sql.DB, deleteStmts []string) error {
	if db == nil {
		return errfmt.Errorf("cleanup: scrub sqlite db is nil")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, pragmaBusyTimeoutZero); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, beginImmediate); err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}

	for _, stmt := range deleteStmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			_, _ = conn.ExecContext(ctx, sqlRollback)
			return err
		}
	}

	if _, err := conn.ExecContext(ctx, sqlCommit); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, pragmaWalCheckpoint); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, sqlVacuum); err != nil {
		return err
	}
	return nil
}
