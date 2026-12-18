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

func TestScrubSQLiteIfUnlocked_AppliesDeletesWhenUnlocked(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{}
	db := openScrubTestDB(t, state)
	defer db.Close()

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{
		"DELETE FROM ItemTable WHERE key = 'composer.composerData'",
		"DELETE FROM cursorDiskKV WHERE key LIKE 'bubbleId:%'",
	})
	if err != nil {
		t.Fatalf("ScrubSQLiteIfUnlocked: %v", err)
	}

	if !state.beganImmediate.Load() {
		t.Fatal("expected BEGIN IMMEDIATE")
	}
	if state.busyTimeout.Load() != 0 {
		t.Fatalf("busy_timeout: got %d want 0", state.busyTimeout.Load())
	}
	if !state.committed.Load() {
		t.Fatal("expected COMMIT")
	}
	executed := state.snapshotExecuted()
	if len(executed) < 2 {
		t.Fatalf("expected delete stmts recorded, got %#v", executed)
	}
}

func TestScrubSQLiteIfUnlocked_DefersWhenBusy(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{busy: true}
	db := openScrubTestDB(t, state)
	defer db.Close()

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{
		"DELETE FROM ItemTable WHERE key = 'composer.composerData'",
	})
	if err == nil {
		t.Fatal("expected busy defer error")
	}
	if !errors.Is(err, ErrSQLiteBusy) && !IsSQLiteBusy(err) {
		t.Fatalf("expected ErrSQLiteBusy, got %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "busy") {
		t.Fatalf("expected busy defer message, got %v", err)
	}
	if len(state.snapshotExecuted()) != 0 {
		t.Fatalf("deletes must not run when busy, got %#v", state.snapshotExecuted())
	}
	if state.committed.Load() {
		t.Fatal("must not commit when busy")
	}
}

// CRIT-1797575417026334000-c2847a1b: busy_timeout pragma failure also defers
// (Gate 4B must not proceed to deletes when the non-blocking lock path fails).
func TestScrubSQLiteIfUnlocked_DefersWhenBusyTimeoutPragmaFails(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{busyOnPragma: true}
	db := openScrubTestDB(t, state)
	defer db.Close()

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{
		"DELETE FROM ItemTable WHERE key = 'composer.composerData'",
	})
	if err == nil {
		t.Fatal("expected busy defer when busy_timeout pragma fails")
	}
	if !IsSQLiteBusy(err) {
		t.Fatalf("expected IsSQLiteBusy, got %v", err)
	}
	if len(state.snapshotExecuted()) != 0 {
		t.Fatalf("deletes must not run when pragma busy, got %#v", state.snapshotExecuted())
	}
	if state.beganImmediate.Load() {
		t.Fatal("must not BEGIN IMMEDIATE after busy pragma failure")
	}
}

func TestScrubSQLiteIfUnlocked_RollsBackOnDeleteError(t *testing.T) {
	t.Parallel()

	state := &scrubFakeState{failDelete: true}
	db := openScrubTestDB(t, state)
	defer db.Close()

	err := ScrubSQLiteIfUnlocked(context.Background(), db, []string{
		"DELETE FROM ItemTable WHERE key = 'bad'",
	})
	if err == nil {
		t.Fatal("expected delete failure")
	}
	if !state.rolledBack.Load() {
		t.Fatal("expected ROLLBACK after delete failure")
	}
	if state.committed.Load() {
		t.Fatal("must not commit after delete failure")
	}
}

type scrubFakeState struct {
	busy         bool
	busyOnPragma bool
	failDelete   bool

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
		sql.Register("cleanup_scrub_fake", &scrubFakeDriver{})
	})
	name := "scrub_" + strings.ReplaceAll(t.Name(), "/", "_")
	scrubStore.Store(name, state)
	t.Cleanup(func() { scrubStore.Delete(name) })

	db, err := sql.Open("cleanup_scrub_fake", name)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	return db
}

var scrubStore sync.Map

type scrubFakeDriver struct{}

func (d *scrubFakeDriver) Open(name string) (driver.Conn, error) {
	v, ok := scrubStore.Load(name)
	if !ok {
		return nil, errors.New("unknown scrub fake db")
	}
	return &scrubFakeConn{state: v.(*scrubFakeState)}, nil
}

type scrubFakeConn struct {
	state *scrubFakeState
}

func (c *scrubFakeConn) Prepare(query string) (driver.Stmt, error) {
	return &scrubFakeStmt{conn: c, query: query}, nil
}

func (c *scrubFakeConn) Close() error { return nil }

func (c *scrubFakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("use BEGIN IMMEDIATE via Exec")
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
	case strings.HasPrefix(upper, "PRAGMA BUSY_TIMEOUT"):
		if c.state.busyOnPragma {
			return nil, errors.New("database is locked")
		}
		c.state.busyTimeout.Store(0)
		return driver.RowsAffected(0), nil
	case strings.Contains(upper, "BEGIN IMMEDIATE"):
		if c.state.busy {
			return nil, errors.New("database is locked")
		}
		c.state.beganImmediate.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "ROLLBACK"):
		c.state.rolledBack.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "COMMIT"):
		c.state.committed.Store(true)
		return driver.RowsAffected(0), nil
	case strings.Contains(upper, "WAL_CHECKPOINT"):
		c.state.checkpointed.Store(true)
		return driver.RowsAffected(0), nil
	case upper == "VACUUM" || strings.HasPrefix(upper, "VACUUM"):
		c.state.vacuumed.Store(true)
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(upper, "DELETE"):
		if c.state.failDelete {
			return nil, errors.New("delete failed")
		}
		c.state.record(q)
		return driver.RowsAffected(1), nil
	default:
		return nil, errors.New("unsupported query: " + q)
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
	return nil, errors.New("query not supported")
}

var (
	_ driver.Conn          = (*scrubFakeConn)(nil)
	_ driver.Execer        = (*scrubFakeConn)(nil)
	_ driver.ExecerContext = (*scrubFakeConn)(nil)
	_ driver.Stmt          = (*scrubFakeStmt)(nil)
)
