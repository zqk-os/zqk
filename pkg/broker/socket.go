package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// BrokerSocketBasename is the Unix domain socket filename for the local broker daemon.
	BrokerSocketBasename = "zqk-privileged-broker.sock"

	// DefaultMaxSocketRequestBytes caps the maximum single JSON RPC frame size accepted by SocketServer (1 MiB).
	DefaultMaxSocketRequestBytes int64 = 1024 * 1024

	// DefaultMaxSocketResponseBytes caps the maximum single JSON RPC response size read by SocketClient (4 MiB).
	DefaultMaxSocketResponseBytes int64 = 4 * 1024 * 1024

	// DefaultSocketReadTimeout bounds how long the server waits to read a client request frame.
	DefaultSocketReadTimeout = 10 * time.Second

	// DefaultSocketWriteTimeout bounds how long the server waits to write a response frame.
	DefaultSocketWriteTimeout = 10 * time.Second

	// DefaultSocketDialTimeout bounds how long SocketClient waits to connect to the local Unix socket.
	DefaultSocketDialTimeout = 5 * time.Second

	// SocketActionPing is the health-check RPC action.
	SocketActionPing = "ping"
	// SocketActionExecute invokes PrivilegedBroker.Execute over the local Unix socket.
	SocketActionExecute = "execute"

	// DecisionDeniedPeerIdentity records a fail-closed Unix socket peer UID verification refusal.
	DecisionDeniedPeerIdentity = "denied_peer_identity"

	socketErrorCodeInvalidRequest    = "invalid_request"
	socketErrorCodePayloadTooLarge   = "payload_too_large"
	socketErrorCodeUnknownAction     = "unknown_action"
	socketErrorCodePeerIdentity      = DecisionDeniedPeerIdentity
	socketErrorCodeDeniedNoGrant     = DecisionDeniedNoGrant
	socketErrorCodeDeniedConstraint  = DecisionDeniedConstraint
	socketErrorCodeUnknownCapability = DecisionDeniedUnknownCapability
	socketErrorCodeExecutionError    = DecisionExecutionError

	brokerRunDirName        = "run"
	socketPeerPrincipal     = "unix-peer"
	socketControlCapability = "broker.socket"
)

// PeerVerifier validates the identity of an incoming Unix domain socket connection
// before any request frame is parsed or dispatched. Returning a non-nil error rejects
// the connection fail-closed.
type PeerVerifier func(conn net.Conn) error

// PeerIdentityError is returned when fail-closed Unix peer UID verification fails.
type PeerIdentityError struct {
	ExpectedUID int
	ActualUID   int
	Reason      string
}

// Error formats the structured peer identity refusal.
func (e *PeerIdentityError) Error() string {
	if e == nil {
		return "broker socket denied: peer identity verification failed"
	}
	if reason := strings.TrimSpace(e.Reason); reason != emptyValue {
		return fmt.Sprintf("broker socket denied: peer identity mismatch (%s)", reason)
	}
	return fmt.Sprintf("broker socket denied: peer uid %d does not match server uid %d", e.ActualUID, e.ExpectedUID)
}

// SocketServerConfig configures a local Unix-socket PrivilegedBroker server.
type SocketServerConfig struct {
	// ProjectRoot is used to derive the canonical project-scoped socket path when SocketPath is empty.
	ProjectRoot string
	// SocketPath overrides the derived socket path (primarily for tests or explicit daemon flags).
	SocketPath string
	// MaxRequestBytes caps the maximum bytes read per request frame (defaults to DefaultMaxSocketRequestBytes).
	MaxRequestBytes int64
	// ReadTimeout bounds per-connection request reads (defaults to DefaultSocketReadTimeout).
	ReadTimeout time.Duration
	// WriteTimeout bounds per-connection response writes (defaults to DefaultSocketWriteTimeout).
	WriteTimeout time.Duration
	// PeerVerifier overrides the default OS peer UID check (primarily for deterministic adversarial tests).
	PeerVerifier PeerVerifier
}

// SocketRequest is the JSON line/frame RPC envelope sent from SocketClient to SocketServer.
type SocketRequest struct {
	Action  string         `json:"action"`
	Request *BrokerRequest `json:"request,omitempty"`
}

// SocketResponse is the JSON line/frame RPC envelope returned by SocketServer to SocketClient.
type SocketResponse struct {
	OK        bool          `json:"ok"`
	Action    string        `json:"action,omitempty"`
	Error     string        `json:"error,omitempty"`
	ErrorCode string        `json:"error_code,omitempty"`
	Result    *BrokerResult `json:"result,omitempty"`
}

// ResolveBrokerSocketPath returns the project-scoped Unix domain socket path for the
// privileged broker (<projectRoot>/.zqk/run/zqk-privileged-broker.sock), falling back to a short
// user-private runtime directory when the canonical path exceeds paths.MaxUnixSocketPathBytes.
func ResolveBrokerSocketPath(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == emptyValue {
		root = paths.ResolveProjectRoot(".")
	}
	canonical := filepath.Join(root, paths.ProjectDataDir, brokerRunDirName, BrokerSocketBasename)
	return paths.ResolveUnixSocketPath(canonical, root)
}

// DefaultPeerUIDVerifier verifies that the connecting Unix socket peer UID matches
// the current process's UID (os.Getuid()). Fails closed if peer credentials cannot be read.
func DefaultPeerUIDVerifier(conn net.Conn) error {
	expectedUID := os.Getuid()
	peerUID, err := peerUIDFromConn(conn)
	if err != nil {
		return &PeerIdentityError{
			ExpectedUID: expectedUID,
			ActualUID:   -1,
			Reason:      err.Error(),
		}
	}
	if peerUID != expectedUID {
		return &PeerIdentityError{
			ExpectedUID: expectedUID,
			ActualUID:   peerUID,
		}
	}
	return nil
}

type socketLifecycleContext struct {
	done chan struct{}
	once sync.Once
}

func newSocketLifecycleContext() *socketLifecycleContext {
	return &socketLifecycleContext{done: make(chan struct{})}
}

func (c *socketLifecycleContext) cancel() {
	c.once.Do(func() { close(c.done) })
}

func (c *socketLifecycleContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *socketLifecycleContext) Done() <-chan struct{}       { return c.done }
func (c *socketLifecycleContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}
func (c *socketLifecycleContext) Value(any) any { return nil }

// SocketServer exposes a PrivilegedBroker over a local owner-only (0600) Unix domain socket
// with fail-closed peer UID verification, bounded request framing, and graceful shutdown.
type SocketServer struct {
	broker       *PrivilegedBroker
	socketPath   string
	listener     net.Listener
	maxReqBytes  int64
	readTimeout  time.Duration
	writeTimeout time.Duration
	peerVerifier PeerVerifier

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once

	mu          sync.Mutex
	activeConns map[net.Conn]struct{}
}

// NewSocketServer binds the local Unix domain socket, restricts permissions to 0600,
// and starts accepting connections in a labeled background goroutine.
func NewSocketServer(broker *PrivilegedBroker, cfg SocketServerConfig) (*SocketServer, error) {
	if broker == nil {
		return nil, errfmt.Errorf("broker socket server: privileged broker is required")
	}

	sockPath := strings.TrimSpace(cfg.SocketPath)
	if sockPath == emptyValue {
		if strings.TrimSpace(cfg.ProjectRoot) == emptyValue {
			return nil, errfmt.Errorf("broker socket server: either ProjectRoot or SocketPath is required")
		}
		sockPath = ResolveBrokerSocketPath(cfg.ProjectRoot)
	}

	if err := paths.EnsureUnixSocketDir(sockPath); err != nil {
		return nil, errfmt.Newf("broker socket server: ensure socket dir").Wrap(err)
	}
	// Clean up any stale socket file left behind by a prior crashed process.
	if rmErr := fileutil.Remove(sockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, paths.WrapUnixSocketBindError(sockPath, err)
	}

	if chmodErr := fileutil.Chmod(sockPath, paths.FilePerm600); chmodErr != nil {
		if closeErr := ln.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		if rmErr := fileutil.Remove(sockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
		return nil, errfmt.Newf("broker socket server: chmod 0600 %s", sockPath).Wrap(chmodErr)
	}

	maxReq := cfg.MaxRequestBytes
	if maxReq <= 0 {
		maxReq = DefaultMaxSocketRequestBytes
	}
	readTimeout := cfg.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = DefaultSocketReadTimeout
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = DefaultSocketWriteTimeout
	}
	verifier := cfg.PeerVerifier
	if verifier == nil {
		verifier = DefaultPeerUIDVerifier
	}

	lifecycleCtx := newSocketLifecycleContext()
	srv := &SocketServer{
		broker:       broker,
		socketPath:   sockPath,
		listener:     ln,
		maxReqBytes:  maxReq,
		readTimeout:  readTimeout,
		writeTimeout: writeTimeout,
		peerVerifier: verifier,
		ctx:          lifecycleCtx,
		cancel:       lifecycleCtx.cancel,
		activeConns:  make(map[net.Conn]struct{}),
	}

	goroutinelabels.NewGoroutine("broker_socket_accept", "accept local unix socket broker connections").
		WithWaitGroup(&srv.wg).
		StartSimple(srv.acceptLoop)

	return srv, nil
}

// SocketPath returns the active Unix domain socket path bound by the server.
func (s *SocketServer) SocketPath() string {
	if s == nil {
		return emptyValue
	}
	return s.socketPath
}

// Close stops accepting new connections, cancels in-flight handlers, waits for all
// active connection goroutines to drain (bounded by ctx), and removes the socket file.
func (s *SocketServer) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.cancel()
		if s.listener != nil {
			if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				closeErr = err
			}
		}
		s.mu.Lock()
		for c := range s.activeConns {
			if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				logging.LogSwallowedError(err)
			}
		}
		s.mu.Unlock()

		done := make(chan struct{})
		goroutinelabels.NewGoroutine("broker_socket_close_wait", "wait for broker socket handlers to drain").
			StartSimple(func() {
				s.wg.Wait()
				close(done)
			})

		if ctx == nil {
			<-done
		} else {
			select {
			case <-done:
			case <-ctx.Done():
				if closeErr == nil {
					closeErr = ctx.Err()
				}
			}
		}

		if rmErr := fileutil.Remove(s.socketPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			if closeErr == nil {
				closeErr = rmErr
			}
		}
	})
	return closeErr
}

func (s *SocketServer) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		s.trackConn(conn)
		c := conn
		goroutinelabels.NewGoroutine("broker_socket_conn", "handle local unix socket broker RPC connection").
			WithWaitGroup(&s.wg).
			StartSimple(func() {
				s.handleConn(c)
			})
	}
}

func (s *SocketServer) trackConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeConns[conn] = struct{}{}
}

func (s *SocketServer) untrackConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.activeConns, conn)
}

func (s *SocketServer) handleConn(conn net.Conn) {
	defer func() {
		s.untrackConn(conn)
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			logging.LogSwallowedError(closeErr)
		}
	}()

	// 1. Fail-closed peer identity verification before parsing any payload or invoking broker.
	if !s.verifyPeerOrDeny(conn) {
		return
	}

	// 2. Read bounded single-frame JSON request under read deadline.
	if err := conn.SetReadDeadline(time.Now().Add(s.readTimeout)); err != nil {
		return
	}
	raw, tooLarge, readErr := readBoundedLine(conn, s.maxReqBytes)
	if tooLarge {
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:        false,
			ErrorCode: socketErrorCodePayloadTooLarge,
			Error:     fmt.Sprintf("broker socket request exceeds maximum allowed size of %d bytes", s.maxReqBytes),
		})
		return
	}
	if readErr != nil {
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:        false,
			ErrorCode: socketErrorCodeInvalidRequest,
			Error:     fmt.Sprintf("read broker socket request: %v", readErr),
		})
		return
	}

	var req SocketRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:        false,
			ErrorCode: socketErrorCodeInvalidRequest,
			Error:     fmt.Sprintf("invalid broker socket JSON request: %v", err),
		})
		return
	}

	s.dispatchSocketAction(conn, req)
}

func (s *SocketServer) verifyPeerOrDeny(conn net.Conn) bool {
	err := s.peerVerifier(conn)
	if err == nil {
		return true
	}
	reqID, reqIDErr := GenerateRequestID()
	if reqIDErr != nil {
		logging.LogSwallowedError(reqIDErr)
	}
	if audit := s.broker.AuditLog(); audit != nil {
		if _, auditErr := audit.Record(AuditEntry{
			RequestID:  reqID,
			Principal:  socketPeerPrincipal,
			Capability: socketControlCapability,
			Operation:  "connect",
			Decision:   DecisionDeniedPeerIdentity,
			Reason:     err.Error(),
		}); auditErr != nil {
			logging.LogSwallowedError(auditErr)
		}
	}
	s.writeResponseBestEffort(conn, SocketResponse{
		OK:        false,
		ErrorCode: socketErrorCodePeerIdentity,
		Error:     err.Error(),
	})
	return false
}

func (s *SocketServer) dispatchSocketAction(conn net.Conn, req SocketRequest) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case SocketActionPing:
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:     true,
			Action: SocketActionPing,
		})
	case SocketActionExecute:
		if req.Request == nil {
			s.writeResponseBestEffort(conn, SocketResponse{
				OK:        false,
				Action:    SocketActionExecute,
				ErrorCode: socketErrorCodeInvalidRequest,
				Error:     "broker socket execute action requires non-nil request payload",
			})
			return
		}
		res, execErr := s.broker.Execute(s.ctx, *req.Request)
		if execErr != nil {
			s.writeResponseBestEffort(conn, SocketResponse{
				OK:        false,
				Action:    SocketActionExecute,
				ErrorCode: classifyBrokerSocketError(execErr),
				Error:     execErr.Error(),
				Result:    &res,
			})
			return
		}
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:     true,
			Action: SocketActionExecute,
			Result: &res,
		})
	default:
		s.writeResponseBestEffort(conn, SocketResponse{
			OK:        false,
			Action:    action,
			ErrorCode: socketErrorCodeUnknownAction,
			Error:     fmt.Sprintf("unsupported broker socket action %q", req.Action),
		})
	}
}

func (s *SocketServer) writeResponseBestEffort(conn net.Conn, resp SocketResponse) {
	if err := s.writeResponse(conn, resp); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (s *SocketServer) writeResponse(conn net.Conn, resp SocketResponse) error {
	if err := conn.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
		return err
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = conn.Write(data)
	return err
}

func readBoundedLine(r io.Reader, maxBytes int64) ([]byte, bool, error) {
	limited := io.LimitReader(r, maxBytes+1)
	reader := bufio.NewReader(limited)
	line, err := reader.ReadBytes('\n')
	if int64(len(line)) > maxBytes {
		return nil, true, nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil, false, errfmt.Errorf("empty request frame")
	}
	return trimmed, false, nil
}

func classifyBrokerSocketError(err error) string {
	if err == nil {
		return emptyValue
	}
	var unkErr *UnknownCapabilityError
	if errors.As(err, &unkErr) {
		return socketErrorCodeUnknownCapability
	}
	var invErr *InvalidRequestError
	if errors.As(err, &invErr) {
		return socketErrorCodeInvalidRequest
	}
	var constraintErr *guard.CapabilityConstraintError
	if errors.As(err, &constraintErr) {
		return socketErrorCodeDeniedConstraint
	}
	var deniedErr *guard.CapabilityDeniedError
	if errors.As(err, &deniedErr) {
		return socketErrorCodeDeniedNoGrant
	}
	return socketErrorCodeExecutionError
}

// SocketClient communicates with a local Unix-socket PrivilegedBroker server.
type SocketClient struct {
	socketPath       string
	DialTimeout      time.Duration
	MaxResponseBytes int64
}

// NewSocketClient constructs a SocketClient targeting socketPath.
func NewSocketClient(socketPath string) *SocketClient {
	return &SocketClient{
		socketPath:       strings.TrimSpace(socketPath),
		DialTimeout:      DefaultSocketDialTimeout,
		MaxResponseBytes: DefaultMaxSocketResponseBytes,
	}
}

// Ping verifies that the local broker socket daemon is reachable and accepts our peer UID.
func (c *SocketClient) Ping(ctx context.Context) error {
	resp, err := c.roundTrip(ctx, SocketRequest{Action: SocketActionPing})
	if err != nil {
		return err
	}
	if !resp.OK {
		return errfmt.Errorf("%s", resp.Error)
	}
	return nil
}

// Execute sends req over the local Unix socket to PrivilegedBroker.Execute and returns
// the bounded, sanitized BrokerResult.
func (c *SocketClient) Execute(ctx context.Context, req BrokerRequest) (*BrokerResult, error) {
	reqCopy := req
	resp, err := c.roundTrip(ctx, SocketRequest{
		Action:  SocketActionExecute,
		Request: &reqCopy,
	})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return resp.Result, errfmt.Errorf("%s", resp.Error)
	}
	if resp.Result == nil {
		return nil, errfmt.Errorf("broker socket client: server returned empty result")
	}
	return resp.Result, nil
}

func (c *SocketClient) roundTrip(ctx context.Context, req SocketRequest) (*SocketResponse, error) {
	if c == nil || c.socketPath == emptyValue {
		return nil, errfmt.Errorf("broker socket client: socket path is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dialTimeout := c.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultSocketDialTimeout
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, errfmt.Newf("broker socket client: dial %s", c.socketPath).Wrap(err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			logging.LogSwallowedError(closeErr)
		}
	}()

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(DefaultRequestTimeout)
	}
	if deadlineErr := conn.SetDeadline(deadline); deadlineErr != nil {
		logging.LogSwallowedError(deadlineErr)
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, errfmt.Newf("broker socket client: marshal request").Wrap(err)
	}
	payload = append(payload, '\n')

	maxResp := c.MaxResponseBytes
	if maxResp <= 0 {
		maxResp = DefaultMaxSocketResponseBytes
	}

	if _, writeErr := conn.Write(payload); writeErr != nil {
		// Fail-closed peer rejection writes a denial then closes. On busy runners the
		// client write can race that close (EPIPE/broken pipe) while the denial is
		// already buffered; prefer surfacing the structured response when readable.
		if resp, readErr := readSocketResponse(conn, maxResp); readErr == nil {
			return resp, nil
		}
		return nil, errfmt.Newf("broker socket client: write request").Wrap(writeErr)
	}

	return readSocketResponse(conn, maxResp)
}

func readSocketResponse(conn net.Conn, maxResp int64) (*SocketResponse, error) {
	raw, tooLarge, readErr := readBoundedLine(conn, maxResp)
	if tooLarge {
		return nil, errfmt.Errorf("broker socket client: response exceeds %d bytes", maxResp)
	}
	if readErr != nil {
		return nil, errfmt.Newf("broker socket client: read response").Wrap(readErr)
	}

	var resp SocketResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, errfmt.Newf("broker socket client: decode response").Wrap(err)
	}
	return &resp, nil
}
