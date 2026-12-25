package broker

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	covBrokerCap       = "cov.boundary"
	covBrokerOp        = "run"
	covBrokerReqID     = "BREQ-COV-001"
	covBrokerReason    = "boundary elevation test"
	covBrokerSockName  = "cov-boundary.sock"
	covBrokerBlockData = "blocking-file"
)

type stubNetAddr string

func (a stubNetAddr) Network() string { return "unix" }
func (a stubNetAddr) String() string  { return string(a) }

type faultSocketConn struct {
	readData        []byte
	readOffset      int
	setReadErr      error
	setWriteErr     error
	setDeadlineErr  error
	writeErr        error
	closeErr        error
	closeCalledOnce sync.Once
	closedCh        chan struct{}
}

func newFaultSocketConn(payload string) *faultSocketConn {
	return &faultSocketConn{
		readData: []byte(payload),
		closedCh: make(chan struct{}),
	}
}

func (c *faultSocketConn) Read(p []byte) (int, error) {
	if c.readOffset >= len(c.readData) {
		return 0, io.EOF
	}
	n := copy(p, c.readData[c.readOffset:])
	c.readOffset += n
	return n, nil
}

func (c *faultSocketConn) Write(p []byte) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	return len(p), nil
}

func (c *faultSocketConn) Close() error {
	c.closeCalledOnce.Do(func() {
		if c.closedCh != nil {
			close(c.closedCh)
		}
	})
	return c.closeErr
}

func (c *faultSocketConn) LocalAddr() net.Addr  { return stubNetAddr("local") }
func (c *faultSocketConn) RemoteAddr() net.Addr { return stubNetAddr("remote") }

func (c *faultSocketConn) SetDeadline(time.Time) error      { return c.setDeadlineErr }
func (c *faultSocketConn) SetReadDeadline(time.Time) error  { return c.setReadErr }
func (c *faultSocketConn) SetWriteDeadline(time.Time) error { return c.setWriteErr }

type faultSocketListener struct {
	mu          sync.Mutex
	steps       []func() (net.Conn, error)
	closeErr    error
	acceptCalls int
}

func (l *faultSocketListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	idx := l.acceptCalls
	l.acceptCalls++
	var fn func() (net.Conn, error)
	if idx < len(l.steps) {
		fn = l.steps[idx]
	}
	l.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil, net.ErrClosed
}

func (l *faultSocketListener) Close() error {
	return l.closeErr
}

func (l *faultSocketListener) Addr() net.Addr {
	return stubNetAddr("fault-listener")
}

func createBlockingNonEmptyDir(t *testing.T, dirPath string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(dirPath, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dirPath, "keep"), []byte(covBrokerBlockData), paths.FilePerm600))
}

func TestBroker_InvalidRequestErrorAndNilAdapterMapInitialization(t *testing.T) {
	t.Parallel()

	invErr := &InvalidRequestError{RequestID: covBrokerReqID, Reason: "missing capability"}
	assert.Contains(t, invErr.Error(), "missing capability")
	assert.Contains(t, invErr.Error(), covBrokerReqID)

	bare := &PrivilegedBroker{}
	require.NoError(t, bare.RegisterAdapter(&mockCapabilityAdapter{capability: covBrokerCap}))
	assert.Equal(t, []string{covBrokerCap}, bare.RegisteredCapabilities())
}

func TestBroker_AuditRecordFailureDuringExecuteAndDenial(t *testing.T) {
	t.Parallel()

	_, _, store, signer, baseAudit := newTestBrokerHarness(t)
	require.NotNil(t, baseAudit)
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte(covBrokerBlockData), paths.FilePerm600))

	failingAudit, err := NewAuditLog(blockedRoot)
	require.NoError(t, err)
	brk, err := NewPrivilegedBroker(store, failingAudit)
	require.NoError(t, err)
	require.NoError(t, brk.RegisterAdapter(&mockCapabilityAdapter{capability: covBrokerCap}))

	_, err = store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: covBrokerCap,
		Principal:  testPrincipalAlice,
		Lifetime:   guard.LifetimeStanding,
		Reason:     covBrokerReason,
	}, signer)
	require.NoError(t, err)

	// Denied path logs audit write failure via recordAuditBestEffort without panicking.
	_, denyErr := brk.Execute(context.Background(), BrokerRequest{
		RequestID:  covBrokerReqID,
		Capability: "unknown.cap",
		Principal:  testPrincipalAlice,
	})
	require.Error(t, denyErr)

	// Authorized execute path fails closed when audit log persistence fails.
	res, execErr := brk.Execute(context.Background(), BrokerRequest{
		RequestID:  covBrokerReqID,
		Capability: covBrokerCap,
		Operation:  covBrokerOp,
		Principal:  testPrincipalAlice,
	})
	require.Error(t, execErr)
	assert.Contains(t, res.Error, "broker audit log")
}

func TestAuditLog_ReadWriteAndHashFailureBoundaries(t *testing.T) {
	t.Parallel()

	// Unmarshalable argument value fails computeAuditEntryHash and AuditLog.Record.
	root := t.TempDir()
	auditLog, err := NewAuditLog(root)
	require.NoError(t, err)
	badEntry := AuditEntry{
		RequestID:         covBrokerReqID,
		Principal:         testPrincipalAlice,
		Capability:        covBrokerCap,
		Decision:          DecisionAllowed,
		ArgumentsRedacted: map[string]any{"fn": func() {}},
	}
	_, err = auditLog.Record(badEntry)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compute entry hash")

	// Read-only audit log file allows readAllLocked but fails OpenFile(O_WRONLY).
	roRoot := t.TempDir()
	roLog, err := NewAuditLog(roRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(roLog.Path()), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(roLog.Path(), nil, 0o400))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(roLog.Path(), paths.FilePerm600); chErr != nil {
			t.Logf("cleanup chmod: %v", chErr)
		}
	})
	_, err = roLog.Record(AuditEntry{RequestID: covBrokerReqID, Principal: testPrincipalAlice, Capability: covBrokerCap, Decision: DecisionAllowed})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "open for append")

	// Unreadable audit log file (0o000) fails readAllLocked and VerifyReport with read_error.
	noReadRoot := t.TempDir()
	noReadLog, err := NewAuditLog(noReadRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(noReadLog.Path()), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(noReadLog.Path(), []byte("{}\n"), 0o000))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(noReadLog.Path(), paths.FilePerm600); chErr != nil {
			t.Logf("cleanup chmod: %v", chErr)
		}
	})
	_, err = noReadLog.Query(AuditQueryFilter{})
	require.Error(t, err)
	report := noReadLog.VerifyReport()
	assert.False(t, report.OK)
	assert.Equal(t, 1, auditFindingKinds(report)[AuditFindingReadError])
}

func TestAuditLog_VerifyReportJournalAndFilesystemBoundaries(t *testing.T) {
	t.Parallel()

	// Audit log path replaced by a directory triggers scanner.Err() in readAllLocked & verifyChainLocked.
	dirRoot := t.TempDir()
	dirLog, err := NewAuditLog(dirRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(dirLog.Path(), paths.DirPerm755))
	_, err = dirLog.Query(AuditQueryFilter{})
	require.Error(t, err)
	dirReport := dirLog.VerifyReport()
	assert.False(t, dirReport.OK)
	assert.GreaterOrEqual(t, auditFindingKinds(dirReport)[AuditFindingReadError], 1)

	// Guard journal blocked by a directory triggers Record journal failure and VerifyReport journal_unreadable.
	jBlockRoot := t.TempDir()
	jBlockLog, err := NewAuditLog(jBlockRoot)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(guard.GuardJournalPath(jBlockRoot), paths.DirPerm755))
	_, err = jBlockLog.Record(AuditEntry{RequestID: covBrokerReqID, Principal: testPrincipalAlice, Capability: covBrokerCap, Decision: DecisionAllowed})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "append guard journal")
	jBlockReport := jBlockLog.VerifyReport()
	assert.False(t, jBlockReport.OK)
	assert.Equal(t, 1, auditFindingKinds(jBlockReport)[AuditFindingJournalUnreadable])

	// verifyEntry records entry_hash_mismatch when hash computation fails.
	hashErrReport := AuditVerifyReport{}
	jBlockLog.verifyEntry(&hashErrReport, AuditEntry{
		RequestID:         covBrokerReqID,
		ArgumentsRedacted: map[string]any{"bad": func() {}},
	}, 0, 1, "")
	assert.Equal(t, 1, auditFindingKinds(hashErrReport)[AuditFindingEntryHashMismatch])

	// crossCheckJournalLocked ignores non-broker events, non-string audit_hash, and blank audit_hash.
	skipRoot := t.TempDir()
	skipLog, err := NewAuditLog(skipRoot)
	require.NoError(t, err)
	_, err = guard.AppendJournalEntry(skipRoot, "non_broker_event", testPrincipalAlice, map[string]any{"audit_hash": "ignored"})
	require.NoError(t, err)
	_, err = guard.AppendJournalEntry(skipRoot, journalEventBrokerAudit, testPrincipalAlice, map[string]any{"audit_hash": 42})
	require.NoError(t, err)
	_, err = guard.AppendJournalEntry(skipRoot, journalEventBrokerAudit, testPrincipalAlice, map[string]any{"audit_hash": "   "})
	require.NoError(t, err)
	skipReport := skipLog.VerifyReport()
	assert.True(t, skipReport.OK)
	assert.Equal(t, 0, skipReport.JournalMirrored)
}

func resolveShortTestSocketPath(t *testing.T, name string) string {
	t.Helper()
	root := t.TempDir()
	sockPath := paths.ResolveUnixSocketPath(filepath.Join(root, name), root)
	require.NoError(t, paths.EnsureUnixSocketDir(sockPath))
	t.Cleanup(func() {
		if rmErr := fileutil.Remove(sockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			t.Logf("cleanup socket %s: %v", sockPath, rmErr)
		}
	})
	return sockPath
}

func TestPeerCred_FailClosedErrorBoundaries(t *testing.T) {
	t.Parallel()

	// Non-Unix net.Conn fails peer credential extraction fail-closed.
	_, err := peerUIDFromConn(newFaultSocketConn(""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires *net.UnixConn")

	// Uninitialized *net.UnixConn fails SyscallConn acquisition fail-closed.
	_, err = peerUIDFromConn(&net.UnixConn{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "acquire raw unix socket conn")

	// Unconnected Unix datagram socket is rejected fail-closed by DefaultPeerUIDVerifier on both
	// Darwin (LOCAL_PEERCRED getsockopt error) and Linux (SO_PEERCRED returns invalid sentinel uid != os.Getuid()).
	sockPath := resolveShortTestSocketPath(t, "dgram.sock")
	dgram, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sockPath, Net: "unixgram"})
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := dgram.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Logf("cleanup dgram close: %v", closeErr)
		}
	})
	peerErr := DefaultPeerUIDVerifier(dgram)
	require.Error(t, peerErr)
	var pie *PeerIdentityError
	require.ErrorAs(t, peerErr, &pie)

	// Closed *net.UnixConn fails rawConn.Control fail-closed on both Linux and Darwin.
	require.NoError(t, dgram.Close())
	_, err = peerUIDFromConn(dgram)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "control raw unix socket conn")
}

func TestSocketServer_StartCloseAndHandlerErrorBoundaries(t *testing.T) {
	t.Parallel()

	_, brk, _, _, baseAudit := newTestBrokerHarness(t)
	require.NotNil(t, baseAudit)

	// EnsureUnixSocketDir fails when parent path is a regular file.
	fileParent := filepath.Join(t.TempDir(), "parent-file")
	require.NoError(t, fileutil.WriteFile(fileParent, []byte(covBrokerBlockData), paths.FilePerm600))
	_, err := NewSocketServer(brk, SocketServerConfig{SocketPath: filepath.Join(fileParent, covBrokerSockName)})
	require.Error(t, err)

	// Non-empty directory at SocketPath fails stale Remove and net.Listen.
	blockingDir := filepath.Join(t.TempDir(), covBrokerSockName)
	createBlockingNonEmptyDir(t, blockingDir)
	_, err = NewSocketServer(brk, SocketServerConfig{SocketPath: blockingDir})
	require.Error(t, err)

	// Fault-injected SocketServer exercises accept transient retry, active conn close error,
	// listener close error, canceled drain context, and non-ENOENT socket removal error.
	lifecycleCtx := newSocketLifecycleContext()
	activeConn := newFaultSocketConn("")
	activeConn.closeErr = errors.New("active conn close failure")
	transientDone := make(chan struct{})
	listener := &faultSocketListener{
		closeErr: errors.New("listener close failure"),
		steps: []func() (net.Conn, error){
			func() (net.Conn, error) { return nil, errors.New("transient accept error") },
			func() (net.Conn, error) {
				close(transientDone)
				return nil, net.ErrClosed
			},
		},
	}

	srv := &SocketServer{
		broker:       brk,
		socketPath:   blockingDir,
		listener:     listener,
		maxReqBytes:  DefaultMaxSocketRequestBytes,
		readTimeout:  DefaultSocketReadTimeout,
		writeTimeout: DefaultSocketWriteTimeout,
		peerVerifier: func(net.Conn) error { return nil },
		ctx:          lifecycleCtx,
		cancel:       lifecycleCtx.cancel,
		activeConns:  map[net.Conn]struct{}{activeConn: {}},
	}

	srv.wg.Add(1)
	goroutinelabels.NewGoroutine("test_broker_accept", "exercise transient accept retry").
		WithWaitGroup(&srv.wg).
		StartSimple(srv.acceptLoop)
	<-transientDone

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	closeErr := srv.Close(canceledCtx)
	srv.wg.Done()
	require.Error(t, closeErr)
	assert.Contains(t, closeErr.Error(), "listener close failure")

	// Second SocketServer verifies ctx.Done() error propagation and socket remove error on Close.
	srv2 := newFaultCloseSocketServer(brk, blockingDir)
	srv2.wg.Add(1)
	err = srv2.Close(canceledCtx)
	srv2.wg.Done()
	require.ErrorIs(t, err, context.Canceled)

	srv3 := newFaultCloseSocketServer(brk, blockingDir)
	err = srv3.Close(context.Background())
	require.Error(t, err)
}

func newFaultCloseSocketServer(brk *PrivilegedBroker, socketPath string) *SocketServer {
	lifecycleCtx := newSocketLifecycleContext()
	return &SocketServer{
		broker:      brk,
		socketPath:  socketPath,
		ctx:         lifecycleCtx,
		cancel:      lifecycleCtx.cancel,
		activeConns: make(map[net.Conn]struct{}),
	}
}

func TestSocketServer_HandlerWriteAndPeerAuditErrorBoundaries(t *testing.T) {
	t.Parallel()

	_, brk, store, _, baseAudit := newTestBrokerHarness(t)
	require.NotNil(t, baseAudit)
	srv := &SocketServer{
		broker:       brk,
		maxReqBytes:  DefaultMaxSocketRequestBytes,
		readTimeout:  DefaultSocketReadTimeout,
		writeTimeout: DefaultSocketWriteTimeout,
		peerVerifier: func(net.Conn) error { return nil },
		activeConns:  make(map[net.Conn]struct{}),
	}

	badDeadlineConn := newFaultSocketConn(`{"action":"ping"}` + "\n")
	badDeadlineConn.setReadErr = errors.New("read deadline failure")
	badDeadlineConn.closeErr = errors.New("handler close failure")
	srv.handleConn(badDeadlineConn)

	badWriteConn := newFaultSocketConn("")
	badWriteConn.setWriteErr = errors.New("write deadline failure")
	require.Error(t, srv.writeResponse(badWriteConn, SocketResponse{OK: true}))

	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte(covBrokerBlockData), paths.FilePerm600))
	badAudit, err := NewAuditLog(blockedRoot)
	require.NoError(t, err)
	badAuditBroker, err := NewPrivilegedBroker(store, badAudit)
	require.NoError(t, err)
	denySrv := &SocketServer{
		broker:       badAuditBroker,
		writeTimeout: DefaultSocketWriteTimeout,
		peerVerifier: func(net.Conn) error { return &PeerIdentityError{ExpectedUID: 100, ActualUID: 200} },
	}
	assert.False(t, denySrv.verifyPeerOrDeny(newFaultSocketConn("")))
}

func startOneShotSocketStub(t *testing.T, response string) string {
	t.Helper()
	sockPath := resolveShortTestSocketPath(t, covBrokerSockName)
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			t.Logf("stub listener close: %v", closeErr)
		}
	})

	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	goroutinelabels.NewGoroutine("test_broker_socket_stub", "serve one-shot broker socket response").
		StartSimple(func() {
			defer close(done)
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			defer func() {
				if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
					t.Logf("stub conn close: %v", closeErr)
				}
			}()
			buf := make([]byte, 512)
			if _, readErr := conn.Read(buf); readErr != nil && !errors.Is(readErr, io.EOF) {
				t.Logf("stub conn read: %v", readErr)
			}
			if response != "" {
				if _, writeErr := conn.Write([]byte(response)); writeErr != nil {
					t.Logf("stub conn write: %v", writeErr)
				}
			}
		})
	return sockPath
}

func TestSocketClient_DefaultConfigAndMalformedResponseBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		response  string
		wantError string
	}{
		{
			name:      "empty_result_on_ok_execute",
			response:  `{"ok":true,"action":"execute"}` + "\n",
			wantError: "empty result",
		},
		{
			name:      "invalid_json_response",
			response:  "{not-valid-json\n",
			wantError: "decode response",
		},
		{
			name:      "eof_without_response",
			response:  "",
			wantError: "read response",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sockPath := startOneShotSocketStub(t, tc.response)
			client := &SocketClient{
				socketPath:       sockPath,
				DialTimeout:      0,
				MaxResponseBytes: 0,
			}
			_, err := client.Execute(context.Background(), BrokerRequest{
				Capability: covBrokerCap,
				Principal:  testPrincipalAlice,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}
}
