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
	"github.com/zqk-os/zqk/pkg/paths"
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
	shmFileName                 = "store.db-shm"
	lockFileName                = "vendor.lock"
	jsonlFileName               = "session.jsonl"
	walQuietPayload             = "wal"
	walHotPayload               = "hot"
	shmHotPayload               = "shm-hot"
	lockHotPayload              = "lock-hot"
	jsonlHotPayload             = "jsonl-hot"
	walDeltaPayloadV1           = "v1"
	walDeltaPayloadGrown        = "v1-grown-content"
	msgFreshWALMustFailQuiet    = "fresh WAL mtime must fail quiet window"
	msgFreshSHMMustFailQuiet    = "fresh -shm mtime must fail quiet window"
	msgFreshLockMustFailQuiet   = "fresh .lock mtime must fail quiet window"
	msgFreshJSONLMustFailQuiet  = "fresh .jsonl mtime must fail quiet window"
	msgByteDeltaMustFailGate3   = "byte delta across poll must fail gate 3"
	msgSimulatedOpenFDsMustBusy = "simulated open agent FDs must report busy"
	msgOpenFDsMustFailGate3     = "open agent FDs must fail gate 3 even when tree is aged"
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
	simulatedAgentHolderName    = "cursor-agent"
	// Keep argv0 as cursor-agent (do not exec-replace into sleep) so pgrep -f still matches.
	simulatedAgentHolderScript   = "#!/bin/sh\nexec 3<\"$1\"\nwhile true; do sleep 30; done\n"
	msgLiveAgentFDMustReportBusy = "live agent process holding FD under root must report busy"
	msgLiveAgentFDMustFailGate3  = "live agent FD under aged tree must fail gate 3"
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

func writeFreshSidecar(t *testing.T, root, name, payload string) string {
	t.Helper()
	path := filepath.Join(root, name)
	require.NoError(t, fileutil.WriteSecureFile(path, []byte(payload)))
	return path
}

func withOpenAgentFDsProbe(t *testing.T, fn func(context.Context, string) (bool, error)) {
	t.Helper()
	prev := openAgentFDsFn
	openAgentFDsFn = fn
	t.Cleanup(func() { openAgentFDsFn = prev })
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
	// Serial: shares openAgentFDsFn with simulated-probe tests.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	busy, err := HasOpenAgentFDs(ctx, filepath.Join(t.TempDir(), missingChildName))
	require.NoError(t, err)
	require.False(t, busy)
}

func TestHasOpenAgentFDs_QuietTree(t *testing.T) {
	// Serial: shares openAgentFDsFn with simulated-probe tests.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, idleTreeFileName), []byte(idleTreeFileName)))

	busy, err := HasOpenAgentFDs(ctx, root)
	require.NoError(t, err)
	require.False(t, busy)
}

func TestWaitPathQuiescent_QuietTree(t *testing.T) {
	// Serial: shares openAgentFDsFn with simulated-probe tests.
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
	// Serial: shares openAgentFDsFn with simulated-probe tests.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, walFileName), []byte(walHotPayload)))

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgFreshWALMustFailQuiet)
}

func TestWaitPathQuiescent_ByteDelta(t *testing.T) {
	// Serial: shares openAgentFDsFn with simulated-probe tests.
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

func TestWaitPathQuiescent_HotSHM(t *testing.T) {
	// Serial: shares openAgentFDsFn with simulated-probe tests.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	_ = writeAgedWAL(t, root, walQuietPayload, 10*time.Second)
	require.FileExists(t, writeFreshSidecar(t, root, shmFileName, shmHotPayload))

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgFreshSHMMustFailQuiet)
}

func TestWaitPathQuiescent_HotLockAndJSONL(t *testing.T) {
	// Serial: shares openAgentFDsFn with simulated-probe tests.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	lockRoot := t.TempDir()
	_ = writeAgedWAL(t, lockRoot, walQuietPayload, 10*time.Second)
	require.FileExists(t, writeFreshSidecar(t, lockRoot, lockFileName, lockHotPayload))
	ok, err := WaitPathQuiescent(ctx, lockRoot, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgFreshLockMustFailQuiet)

	jsonlRoot := t.TempDir()
	_ = writeAgedWAL(t, jsonlRoot, walQuietPayload, 10*time.Second)
	require.FileExists(t, writeFreshSidecar(t, jsonlRoot, jsonlFileName, jsonlHotPayload))
	ok, err = WaitPathQuiescent(ctx, jsonlRoot, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgFreshJSONLMustFailQuiet)
}

func TestHasOpenAgentFDs_SimulatedOpenFDsFailClosed(t *testing.T) {
	// Serial: mutates package-level openAgentFDsFn.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	_ = writeAgedWAL(t, root, walQuietPayload, 10*time.Second)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return true, nil
	})

	busy, err := HasOpenAgentFDs(ctx, root)
	require.NoError(t, err)
	require.True(t, busy, msgSimulatedOpenFDsMustBusy)
}

func TestWaitPathQuiescent_SimulatedOpenFDsFailClosed(t *testing.T) {
	// Serial: mutates package-level openAgentFDsFn.
	ctx, cancel := withShortTimeout(t)
	defer cancel()

	root := t.TempDir()
	_ = writeAgedWAL(t, root, walQuietPayload, 10*time.Second)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return true, nil
	})

	ok, err := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, err)
	require.False(t, ok, msgOpenFDsMustFailGate3)
}

func TestHasOpenAgentFDs_LiveAgentHoldsFDUnderRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip(skipUnixProcessGroupsMsg)
	}
	// Serial: shares openAgentFDsFn with simulated-probe tests.

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	root := t.TempDir()
	heldPath := writeAgedWAL(t, root, walQuietPayload, 10*time.Second)

	binDir := t.TempDir()
	holderPath := filepath.Join(binDir, simulatedAgentHolderName)
	require.NoError(t, fileutil.WriteSecureFile(holderPath, []byte(simulatedAgentHolderScript)))
	require.NoError(t, fileutil.Chmod(holderPath, paths.FilePerm755))

	cmd := managedcmd.ManagedCommand(t, ctx, holderPath, heldPath)
	require.NoError(t, cmd.Start())

	deadline := time.Now().Add(5 * time.Second)
	var (
		busy bool
		err  error
	)
	for time.Now().Before(deadline) {
		busy, err = HasOpenAgentFDs(ctx, root)
		require.NoError(t, err)
		if busy {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	require.True(t, busy, msgLiveAgentFDMustReportBusy)

	ok, waitErr := WaitPathQuiescent(ctx, root, DefaultQuietWindow)
	require.NoError(t, waitErr)
	require.False(t, ok, msgLiveAgentFDMustFailGate3)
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
	require.True(t, IsSQLiteBusy(err), "CRIT busy defer must surface via IsSQLiteBusy")
}

// CRIT-1797575417026334000-c2847a1b: Probe and Scrub share the busy sentinel so
// callers can uniformly defer mutations when Gate 4 cannot take a write lock.
func TestProbeAndScrub_BusyDeferShareErrSQLiteBusy(t *testing.T) {
	t.Parallel()
	ensureStubDrivers()

	probeDB, err := sql.Open(stubDriverBusyName, "busy-probe-share")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, probeDB.Close()) })

	probeErr := ProbeSQLiteUnlocked(context.Background(), probeDB)
	require.Error(t, probeErr)
	require.True(t, IsSQLiteBusy(probeErr))

	state := &scrubFakeState{busy: true}
	scrubDB := openScrubTestDB(t, state)
	t.Cleanup(func() { _ = scrubDB.Close() })

	scrubErr := ScrubSQLiteIfUnlocked(context.Background(), scrubDB, []string{
		"DELETE FROM ItemTable WHERE key = 'composer.composerData'",
	})
	require.Error(t, scrubErr)
	require.True(t, IsSQLiteBusy(scrubErr))
	require.Empty(t, state.snapshotExecuted())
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
