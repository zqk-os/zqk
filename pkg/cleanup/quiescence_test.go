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

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	stubDriverBusyName          = "cleanup-busy-stub"
	stubDriverReadyName         = "cleanup-ready-stub"
	skipUnixProcessGroupsMsg    = "process groups are a unix gate"
	msgLivePgidMustFailGate1    = "live process group must fail gate 1"
	msgDrainedPgidMustPassGate1 = "drained process group must pass gate 1"
	missingChildName            = "does-not-exist"
	idleTreeFileName            = "idle.txt"
	walFileName                 = "store.db-wal"
	walQuietPayload             = "wal"
	walHotPayload               = "hot"
	walDeltaPayloadV1           = "v1"
	walDeltaPayloadGrown        = "v1-grown-content"
	msgFreshWALMustFailQuiet    = "fresh WAL mtime must fail quiet window"
	msgByteDeltaMustFailGate3   = "byte delta across poll must fail gate 3"
	agentCursorAgentCmdline     = "/usr/bin/cursor-agent --acp"
	agentLanguageServerComm     = "language_server_mac_arm"
	agentClaudeComm             = "claude"
	nonAgentSleep               = "sleep"
	nonAgentZsh                 = "zsh"
	unexpectedQueryPrefix       = "unexpected query: "
	vendorRootProbePath         = "/tmp/vendor-root"
	otherRootProbePath          = "/tmp/other"
	byteDeltaWriterName         = "cleanup_byte_delta_writer"
	byteDeltaWriterPurpose      = "mutate wal bytes during quiescence poll"
)

var registerStubDriversOnce sync.Once

func ensureStubDrivers() {
	registerStubDriversOnce.Do(func() {
		sql.Register(stubDriverBusyName, busyStubDriver{})
		sql.Register(stubDriverReadyName, readyStubDriver{})
	})
}

func withShortTimeout(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 5*time.Second)
}

func agePath(t *testing.T, path string, age time.Duration) {
	t.Helper()
	old := time.Now().Add(-age)
	require.NoError(t, fileutil.Chtimes(path, old, old))
}

func writeAgedWAL(t *testing.T, root, payload string, age time.Duration) string {
	t.Helper()
	path := filepath.Join(root, walFileName)
	require.NoError(t, fileutil.WriteSecureFile(path, []byte(payload)))
	agePath(t, path, age)
	agePath(t, root, age)
	return path
}

func TestIsProcessGroupDead_NonPositive(t *testing.T) {
	t.Parallel()
	require.True(t, IsProcessGroupDead(0))
	require.True(t, IsProcessGroupDead(-1))
}

func TestIsProcessGroupDead_LiveAndDrained(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip(skipUnixProcessGroupsMsg)
	}
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := managedcmd.ManagedCommand(t, ctx, "sleep", "30")
	require.NoError(t, cmd.Start())
	require.NotNil(t, cmd.Process)

	pgid := cmd.Process.Pid
	require.False(t, IsProcessGroupDead(pgid), msgLivePgidMustFailGate1)

	require.NoError(t, managedcmd.KillManagedProcessGroup(cmd))
	waitErr := cmd.Wait()
	require.Error(t, waitErr)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if IsProcessGroupDead(pgid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.True(t, IsProcessGroupDead(pgid), msgDrainedPgidMustPassGate1)
}

func TestHasOpenAgentFDs_MissingRoot(t *testing.T) {
	t.Parallel()
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	busy, err := HasOpenAgentFDs(ctx, filepath.Join(t.TempDir(), missingChildName))
	require.NoError(t, err)
	require.False(t, busy)
}

func TestHasOpenAgentFDs_QuietTree(t *testing.T) {
	t.Parallel()
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, idleTreeFileName), []byte(idleTreeFileName)))

	busy, err := HasOpenAgentFDs(ctx, root)
	require.NoError(t, err)
	require.False(t, busy)
}

func TestWaitPathQuiescent_QuietTree(t *testing.T) {
	t.Parallel()
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	path := writeAgedWAL(t, root, walQuietPayload, 10*time.Second)
	require.FileExists(t, path)

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestWaitPathQuiescent_RecentMtime(t *testing.T) {
	t.Parallel()
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, walFileName), []byte(walHotPayload)))

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgFreshWALMustFailQuiet)
}

func TestWaitPathQuiescent_ByteDelta(t *testing.T) {
	t.Parallel()
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	path := writeAgedWAL(t, root, walDeltaPayloadV1, 10*time.Second)

	done := make(chan struct{})
	goroutinelabels.NewGoroutine(byteDeltaWriterName, byteDeltaWriterPurpose).
		WithContext(ctx).
		StartSimple(func() {
			defer close(done)
			time.Sleep(QuiescenceByteDeltaInterval / 4)
			require.NoError(t, fileutil.WriteSecureFile(path, []byte(walDeltaPayloadGrown)))
			agePath(t, path, 10*time.Second)
			agePath(t, root, 10*time.Second)
		})

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	<-done
	require.NoError(t, err)
	require.False(t, ok, msgByteDeltaMustFailGate3)
}

func TestProbeSQLiteUnlocked_NilDB(t *testing.T) {
	t.Parallel()
	err := ProbeSQLiteUnlocked(context.Background(), nil)
	require.Error(t, err)
}

func TestProbeSQLiteUnlocked_BusyDefers(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()
	db, err := sql.Open(stubDriverBusyName, "busy")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	err = ProbeSQLiteUnlocked(context.Background(), db)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrSQLiteBusy))
}

func TestProbeSQLiteUnlocked_Ready(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()
	db, err := sql.Open(stubDriverReadyName, "ready")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	require.NoError(t, ProbeSQLiteUnlocked(context.Background(), db))
}

func TestPathUnderRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Clean(vendorRootProbePath)
	require.True(t, pathUnderRoot(root, root))
	require.True(t, pathUnderRoot(root, filepath.Join(root, "a", "b")))
	require.False(t, pathUnderRoot(root, root+"-sibling"))
	require.False(t, pathUnderRoot(root, otherRootProbePath))
}

func TestMatchesAgentProcess(t *testing.T) {
	t.Parallel()
	require.True(t, matchesAgentProcess(agentCursorAgentCmdline))
	require.True(t, matchesAgentProcess(agentLanguageServerComm))
	require.True(t, matchesAgentProcess(agentClaudeComm))
	require.False(t, matchesAgentProcess(nonAgentSleep))
	require.False(t, matchesAgentProcess(nonAgentZsh))
}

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
		return nil, errors.New(unexpectedQueryPrefix + query)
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
