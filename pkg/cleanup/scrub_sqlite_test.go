// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	sqlDeleteComposerData = "DELETE FROM ItemTable WHERE key = 'composer.composerData'"
	sqlDeleteBubbleIDs    = "DELETE FROM cursorDiskKV WHERE key LIKE 'bubbleId:%'"
	sqlDeleteBadRow       = "DELETE FROM ItemTable WHERE key = 'bad'"

	scrubFakeDriverName = "cleanup_scrub_fake"
	errUnknownScrubDB   = "unknown scrub fake db"
	errUseBeginExec     = "use BEGIN IMMEDIATE via Exec"
	errDBLocked         = "database is locked"
	errUnsupportedQuery = "unsupported query: "
	errQueryUnsupported = "query not supported"
	prefixPragmaBusy    = "PRAGMA BUSY_TIMEOUT"
	tokenBeginImmediate = "BEGIN IMMEDIATE"
	tokenWalCheckpoint  = "WAL_CHECKPOINT"

	msgScrubErrFmt              = "ScrubSQLiteIfUnlocked: %v"
	msgExpectedBeginImmediate   = "expected BEGIN IMMEDIATE"
	msgBusyTimeoutFmt           = "busy_timeout: got %d want 0"
	msgExpectedCommit           = "expected COMMIT"
	msgExpectedDeletesFmt       = "expected delete stmts recorded, got %#v"
	msgExpectedBusyDefer        = "expected busy defer error"
	msgExpectedErrSQLiteBusyFmt = "expected ErrSQLiteBusy, got %v"
	msgExpectedBusyMessageFmt   = "expected busy defer message, got %v"
	msgDeletesMustNotRunFmt     = "deletes must not run when busy, got %#v"
	msgMustNotCommitWhenBusy    = "must not commit when busy"
	msgMustNotBeginAfterPragma  = "must not BEGIN IMMEDIATE after busy pragma failure"
	msgExpectedDeleteFailure    = "expected delete failure"
	msgExpectedRollback         = "expected ROLLBACK after delete failure"
	msgMustNotCommitAfterDelete = "must not commit after delete failure"
	msgSqlOpenFmt               = "sql.Open: %v"
)

func TestScrubSQLiteIfUnlocked_AppliesDeletesWhenUnlocked(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{}
	db := openScrubTestDB(t, state)

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{
		sqlDeleteComposerData,
		sqlDeleteBubbleIDs,
	})
	if err != nil {
		t.Fatalf(msgScrubErrFmt, err)
	}

	if !state.beganImmediate.Load() {
		t.Fatal(msgExpectedBeginImmediate)
	}
	if state.busyTimeout.Load() != 0 {
		t.Fatalf(msgBusyTimeoutFmt, state.busyTimeout.Load())
	}
	if !state.committed.Load() {
		t.Fatal(msgExpectedCommit)
	}
	executed := state.snapshotExecuted()
	if len(executed) < 2 {
		t.Fatalf(msgExpectedDeletesFmt, executed)
	}
}

func TestScrubSQLiteIfUnlocked_DefersWhenBusy(t *testing.T) {
	t.Parallel()
	assertScrubBusyDefer(t, &scrubFakeState{busy: true}, false)
}

// CRIT-1797575417026334000-c2847a1b: busy_timeout pragma failure also defers.
func TestScrubSQLiteIfUnlocked_DefersWhenBusyTimeoutPragmaFails(t *testing.T) {
	t.Parallel()
	assertScrubBusyDefer(t, &scrubFakeState{busyOnPragma: true}, true)
}

// CRIT-1797575417026334000-c2847a1b: Probe and Scrub share ErrSQLiteBusy.
func TestProbeAndScrub_BusyDeferShareErrSQLiteBusy(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()

	probeDB, err := sql.Open(stubDriverBusyName, "busy")
	if err != nil {
		t.Fatalf(msgSqlOpenFmt, err)
	}
	t.Cleanup(func() {
		if cerr := probeDB.Close(); cerr != nil {
			t.Errorf("probeDB.Close: %v", cerr)
		}
	})

	probeErr := ProbeSQLiteUnlocked(context.Background(), probeDB)
	if probeErr == nil || !IsSQLiteBusy(probeErr) {
		t.Fatalf(msgExpectedErrSQLiteBusyFmt, probeErr)
	}

	assertScrubBusyDefer(t, &scrubFakeState{busy: true}, false)
}

func TestScrubSQLiteIfUnlocked_RollsBackOnDeleteError(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{failDelete: true}
	db := openScrubTestDB(t, state)

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{sqlDeleteBadRow})
	if err == nil {
		t.Fatal(msgExpectedDeleteFailure)
	}
	if !state.rolledBack.Load() {
		t.Fatal(msgExpectedRollback)
	}
	if state.committed.Load() {
		t.Fatal(msgMustNotCommitAfterDelete)
	}
}

func TestScrubSQLiteIfUnlocked_ErrorBranchesAndCloseFailure(t *testing.T) {
	t.Parallel()

	// Nil DB fails closed.
	if err := ScrubSQLiteIfUnlocked(context.Background(), nil, []string{sqlDeleteComposerData}); err == nil {
		t.Fatal("expected error for nil db")
	}

	// Closed DB fails db.Conn.
	closedState := &scrubFakeState{}
	closedDB := openScrubTestDB(t, closedState)
	if err := closedDB.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	if err := ScrubSQLiteIfUnlocked(context.Background(), closedDB, []string{sqlDeleteComposerData}); err == nil {
		t.Fatal("expected error for closed db")
	}

	cases := []struct {
		name      string
		makeState func() *scrubFakeState
		want      string
	}{
		{name: "delete_and_rollback_fail", makeState: func() *scrubFakeState { return &scrubFakeState{failDelete: true, failRollback: true} }, want: "rollback"},
		{name: "commit_fails", makeState: func() *scrubFakeState { return &scrubFakeState{failCommit: true} }, want: "commit failed"},
		{name: "checkpoint_fails", makeState: func() *scrubFakeState { return &scrubFakeState{failCheckpoint: true} }, want: "checkpoint failed"},
		{name: "vacuum_fails", makeState: func() *scrubFakeState { return &scrubFakeState{failVacuum: true} }, want: "vacuum failed"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openScrubTestDB(t, tc.makeState())
			err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{sqlDeleteComposerData})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func assertScrubBusyDefer(t *testing.T, state *scrubFakeState, expectNoBegin bool) {
	t.Helper()
	db := openScrubTestDB(t, state)
	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{sqlDeleteComposerData})
	if err == nil {
		t.Fatal(msgExpectedBusyDefer)
	}
	if !IsSQLiteBusy(err) {
		t.Fatalf(msgExpectedErrSQLiteBusyFmt, err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "busy") {
		t.Fatalf(msgExpectedBusyMessageFmt, err)
	}
	if len(state.snapshotExecuted()) != 0 {
		t.Fatalf(msgDeletesMustNotRunFmt, state.snapshotExecuted())
	}
	if state.committed.Load() {
		t.Fatal(msgMustNotCommitWhenBusy)
	}
	if expectNoBegin && state.beganImmediate.Load() {
		t.Fatal(msgMustNotBeginAfterPragma)
	}
}

type scrubFakeState struct {
	busy           bool
	busyOnPragma   bool
	failDelete     bool
	failRollback   bool
	failCommit     bool
	failCheckpoint bool
	failVacuum     bool
	failClose      bool

	busyTimeout    atomic.Int32
	beganImmediate atomic.Bool
	committed      atomic.Bool
	rolledBack     atomic.Bool
	checkpointed   atomic.Bool
	vacuumed       atomic.Bool

	mu       sync.Mutex
	executed []string
}

func (s *scrubFakeState) record(stmt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executed = append(s.executed, stmt)
}

func (s *scrubFakeState) snapshotExecuted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.executed))
	copy(out, s.executed)
	return out
}

var scrubDriverOnce sync.Once

func openScrubTestDB(t *testing.T, state *scrubFakeState) *sql.DB {
	t.Helper()
	scrubDriverOnce.Do(func() {
		sql.Register(scrubFakeDriverName, &scrubFakeDriver{})
	})
	name := "scrub_" + strings.ReplaceAll(t.Name(), "/", "_")
	scrubStore.Store(name, state)
	t.Cleanup(func() { scrubStore.Delete(name) })

	db, err := sql.Open(scrubFakeDriverName, name)
	if err != nil {
		t.Fatalf(msgSqlOpenFmt, err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("scrubDB.Close: %v", cerr)
		}
	})
	return db
}

var scrubStore sync.Map

type scrubFakeDriver struct{}

func (d *scrubFakeDriver) Open(name string) (driver.Conn, error) {
	v, ok := scrubStore.Load(name)
	if !ok {
		return nil, errors.New(errUnknownScrubDB)
	}
	return &scrubFakeConn{state: v.(*scrubFakeState)}, nil
}

type scrubFakeConn struct {
	state *scrubFakeState
}

func (c *scrubFakeConn) Prepare(query string) (driver.Stmt, error) {
	return &scrubFakeStmt{conn: c, query: query}, nil
}

func (c *scrubFakeConn) Close() error {
	if c.state.failClose {
		return errors.New("close failed")
	}
	return nil
}

func (c *scrubFakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New(errUseBeginExec)
}

func (c *scrubFakeConn) Exec(query string, _ []driver.Value) (driver.Result, error) {
	return c.exec(query)
}

func (c *scrubFakeConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	return c.exec(query)
}

func (c *scrubFakeConn) exec(query string) (driver.Result, error) {
	q := strings.TrimSpace(query)
	upper := strings.ToUpper(q)

	switch {
	case strings.HasPrefix(upper, prefixPragmaBusy):
		if c.state.busyOnPragma {
			return nil, errors.New(errDBLocked)
		}
		c.state.busyTimeout.Store(0)
		return driver.RowsAffected(0), nil
	case strings.Contains(upper, tokenBeginImmediate):
		if c.state.busy {
			return nil, errors.New(errDBLocked)
		}
		c.state.beganImmediate.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "ROLLBACK"):
		if c.state.failRollback {
			return nil, errors.New("rollback failed")
		}
		c.state.rolledBack.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "COMMIT"):
		if c.state.failCommit {
			return nil, errors.New("commit failed")
		}
		c.state.committed.Store(true)
		return driver.RowsAffected(0), nil
	case strings.Contains(upper, tokenWalCheckpoint):
		if c.state.failCheckpoint {
			return nil, errors.New("checkpoint failed")
		}
		c.state.checkpointed.Store(true)
		return driver.RowsAffected(0), nil
	case upper == "VACUUM" || strings.HasPrefix(upper, "VACUUM"):
		if c.state.failVacuum {
			return nil, errors.New("vacuum failed")
		}
		c.state.vacuumed.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "DELETE"):
		if c.state.failDelete {
			return nil, errors.New("delete failed")
		}
		c.state.record(q)
		return driver.RowsAffected(1), nil
	default:
		return nil, errors.New(errUnsupportedQuery + q)
	}
}

type scrubFakeStmt struct {
	conn  *scrubFakeConn
	query string
}

func (s *scrubFakeStmt) Close() error  { return nil }
func (s *scrubFakeStmt) NumInput() int { return -1 }

func (s *scrubFakeStmt) Exec(args []driver.Value) (driver.Result, error) {
	_ = args
	return s.conn.exec(s.query)
}

func (s *scrubFakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	_ = args
	return nil, errors.New(errQueryUnsupported)
}

var (
	_ driver.Conn          = (*scrubFakeConn)(nil)
	_ driver.ExecerContext = (*scrubFakeConn)(nil)
	_ driver.Stmt          = (*scrubFakeStmt)(nil)
)
