package cleanup

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var registerStubDriversOnce sync.Once

func ensureStubDrivers() {
	registerStubDriversOnce.Do(func() {
		sql.Register("cleanup-busy-stub", busyStubDriver{})
		sql.Register("cleanup-ready-stub", readyStubDriver{})
	})
}

func TestIsProcessGroupDead_NonPositive(t *testing.T) {
	t.Parallel()
	require.True(t, IsProcessGroupDead(0))
	require.True(t, IsProcessGroupDead(-1))
}

func TestIsProcessGroupDead_LiveAndDrained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are a unix gate")
	}
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := managedcmd.ManagedCommand(t, ctx, "sleep", "30")
	require.NoError(t, cmd.Start())
	require.NotNil(t, cmd.Process)

	pgid := cmd.Process.Pid
	require.False(t, IsProcessGroupDead(pgid), "live process group must fail gate 1")

	require.NoError(t, managedcmd.KillManagedProcessGroup(cmd))
	_ = cmd.Wait()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if IsProcessGroupDead(pgid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.True(t, IsProcessGroupDead(pgid), "drained process group must pass gate 1")
}

func TestHasOpenAgentFDs_MissingRoot(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	busy, err := HasOpenAgentFDs(ctx, filepath.Join(t.TempDir(), "does-not-exist"))
	require.NoError(t, err)
	require.False(t, busy)
}

func TestHasOpenAgentFDs_QuietTree(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, "idle.txt"), []byte("idle")))

	busy, err := HasOpenAgentFDs(ctx, root)
	require.NoError(t, err)
	require.False(t, busy)
}

func TestWaitPathQuiescent_QuietTree(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	path := filepath.Join(root, "store.db-wal")
	require.NoError(t, fileutil.WriteSecureFile(path, []byte("wal")))
	old := time.Now().Add(-10 * time.Second)
	require.NoError(t, fileutil.Chtimes(path, old, old))
	require.NoError(t, fileutil.Chtimes(root, old, old))

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestWaitPathQuiescent_RecentMtime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	path := filepath.Join(root, "store.db-wal")
	require.NoError(t, fileutil.WriteSecureFile(path, []byte("hot")))

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, "fresh WAL mtime must fail quiet window")
}

func TestWaitPathQuiescent_ByteDelta(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	path := filepath.Join(root, "store.db-wal")
	require.NoError(t, fileutil.WriteSecureFile(path, []byte("v1")))
	old := time.Now().Add(-10 * time.Second)
	require.NoError(t, fileutil.Chtimes(path, old, old))
	require.NoError(t, fileutil.Chtimes(root, old, old))

	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(QuiescenceByteDeltaInterval / 4)
		_ = fileutil.WriteSecureFile(path, []byte("v1-grown-content"))
		_ = fileutil.Chtimes(path, old, old)
		_ = fileutil.Chtimes(root, old, old)
	}()

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	<-done
	require.NoError(t, err)
	require.False(t, ok, "byte delta across poll must fail gate 3")
}

func TestProbeSQLiteUnlocked_NilDB(t *testing.T) {
	t.Parallel()
	err := ProbeSQLiteUnlocked(context.Background(), nil)
	require.Error(t, err)
}

func TestProbeSQLiteUnlocked_BusyDefers(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()
	db, err := sql.Open("cleanup-busy-stub", "busy")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	err = ProbeSQLiteUnlocked(context.Background(), db)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrSQLiteBusy))
}

func TestProbeSQLiteUnlocked_Ready(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()
	db, err := sql.Open("cleanup-ready-stub", "ready")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, ProbeSQLiteUnlocked(context.Background(), db))
}

func TestPathUnderRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Clean("/tmp/vendor-root")
	require.True(t, pathUnderRoot(root, root))
	require.True(t, pathUnderRoot(root, filepath.Join(root, "a", "b")))
	require.False(t, pathUnderRoot(root, root+"-sibling"))
	require.False(t, pathUnderRoot(root, "/tmp/other"))
}

func TestMatchesAgentProcess(t *testing.T) {
	t.Parallel()
	require.True(t, matchesAgentProcess("/usr/bin/cursor-agent --acp"))
	require.True(t, matchesAgentProcess("language_server_mac_arm"))
	require.True(t, matchesAgentProcess("claude"))
	require.False(t, matchesAgentProcess("sleep"))
	require.False(t, matchesAgentProcess("zsh"))
}

// --- stub sql drivers for gate 4 ---

type busyStubDriver struct{}

func (busyStubDriver) Open(string) (driver.Conn, error) { return &busyStubConn{}, nil }

type busyStubConn struct{}

func (c *busyStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (c *busyStubConn) Close() error              { return nil }
func (c *busyStubConn) Begin() (driver.Tx, error) { return nil, errors.New("unused") }
func (c *busyStubConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if query == pragmaBusyTimeout || query == beginImmediate {
		return nil, errBusy
	}
	return driver.RowsAffected(0), nil
}

var errBusy = errors.New("database is locked")

type readyStubDriver struct{}

func (readyStubDriver) Open(string) (driver.Conn, error) {
	return &readyStubConn{state: new(atomic.Int32)}, nil
}

type readyStubConn struct {
	state *atomic.Int32
}

func (c *readyStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (c *readyStubConn) Close() error              { return nil }
func (c *readyStubConn) Begin() (driver.Tx, error) { return nil, errors.New("unused") }
func (c *readyStubConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	switch query {
	case pragmaBusyTimeout:
		return driver.RowsAffected(0), nil
	case beginImmediate:
		c.state.Store(1)
		return driver.RowsAffected(0), nil
	case rollbackSQL:
		c.state.Store(0)
		return driver.RowsAffected(0), nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

var (
	_ driver.Conn          = (*busyStubConn)(nil)
	_ driver.ExecerContext = (*busyStubConn)(nil)
	_ driver.Conn          = (*readyStubConn)(nil)
	_ driver.ExecerContext = (*readyStubConn)(nil)
	_ driver.Driver        = busyStubDriver{}
	_ driver.Driver        = readyStubDriver{}
)
