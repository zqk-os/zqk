// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"database/sql"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	sqlRollback         = "ROLLBACK"
	sqlCommit           = "COMMIT"
	pragmaWalCheckpoint = "PRAGMA wal_checkpoint(TRUNCATE)"
	sqlVacuum           = "VACUUM"
	errScrubDeleteFmt   = "cleanup: scrub delete failed: %v (rollback: %v)"
)

// ScrubSQLiteIfUnlocked runs deleteStmts inside a non-blocking write transaction.
// Uses busy_timeout=0 + BEGIN IMMEDIATE so a locked Electron/daemon DB fails
// immediately; callers must defer rather than rm shared state.vscdb files.
// Busy failures wrap ErrSQLiteBusy (Gate 4 lock probe shared with ProbeSQLiteUnlocked).
// Prefer ProbeSQLiteUnlocked when only readiness is needed without applying deletes.
// Spec: docs/specs/vendor-data-purge.md Gate 4B.
func ScrubSQLiteIfUnlocked(ctx context.Context, db *sql.DB, deleteStmts []string) (err error) {
	ctx, err = prepareSQLiteContext(ctx, db)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	if _, err = conn.ExecContext(ctx, pragmaBusyTimeout); err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}
	if _, err = conn.ExecContext(ctx, beginImmediate); err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}

	for _, stmt := range deleteStmts {
		if _, err = conn.ExecContext(ctx, stmt); err != nil {
			if _, rbErr := conn.ExecContext(ctx, sqlRollback); rbErr != nil {
				return errfmt.Errorf(errScrubDeleteFmt, err, rbErr)
			}
			return err
		}
	}

	if _, err = conn.ExecContext(ctx, sqlCommit); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, pragmaWalCheckpoint); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, sqlVacuum); err != nil {
		return err
	}
	return nil
}

func prepareSQLiteContext(ctx context.Context, db *sql.DB) (context.Context, error) {
	if db == nil {
		return ctx, errfmt.Errorf("%s", errNilSQLiteDB)
	}
	return concurrency.ContextOrBackground(ctx), nil
}
