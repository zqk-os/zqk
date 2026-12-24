package overseer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// IPCRequest represents a command sent over the domain socket.
type IPCRequest struct {
	Action string      `json:"action"` // "status", "start", "stop", "restart", "enable", "disable", "add", "remove", "shutdown"
	Target string      `json:"target,omitempty"`
	Spec   *DaemonSpec `json:"spec,omitempty"`
}

// IPCResponse represents the overseer response envelope.
type IPCResponse struct {
	Success bool           `json:"success"`
	Error   string         `json:"error,omitempty"`
	Daemons []DaemonStatus `json:"daemons,omitempty"`
}

// SocketPath returns the resolved path to the overseer Unix socket,
// falling back to a short user-private runtime path when the canonical path
// exceeds paths.MaxUnixSocketPathBytes.
func SocketPath(projectRoot string) string {
	canonical := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "daemon", "overseer.sock")
	return paths.ResolveUnixSocketPath(canonical, projectRoot)
}

// IPCServer handles local client connections over a domain socket.
type IPCServer struct {
	socketPath string
	listener   net.Listener
	supervisor *Supervisor
	onShutdown func()
	mu         sync.Mutex
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

// NewIPCServer creates an IPCServer instance.
func NewIPCServer(socketPath string, supervisor *Supervisor) *IPCServer {
	return &IPCServer{
		socketPath: socketPath,
		supervisor: supervisor,
		stopCh:     make(chan struct{}),
	}
}

// SetShutdownHandler registers a callback invoked asynchronously when a client
// sends a "shutdown" IPC action.
func (s *IPCServer) SetShutdownHandler(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onShutdown = fn
}

// Start begins listening on the Unix domain socket.
func (s *IPCServer) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := paths.EnsureUnixSocketDir(s.socketPath); err != nil {
		return errfmt.Newf("mkdir socket dir %s", filepath.Dir(s.socketPath)).Wrap(err)
	}

	// Remove stale socket if exists
	if rmErr := fileutil.Remove(s.socketPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}

	l, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return paths.WrapUnixSocketBindError(s.socketPath, err)
	}
	if chmodErr := fileutil.Chmod(s.socketPath, paths.FilePerm600); chmodErr != nil {
		logging.LogSwallowedError(chmodErr)
	}
	s.listener = l

	goroutinelabels.NewGoroutine("overseer_ipc_serve", "listen and accept overseer IPC connections").
		StartSimple(s.serve)
	return nil
}

// Stop closes the domain socket listener and drains active connections.
func (s *IPCServer) Stop() error {
	s.mu.Lock()
	select {
	case <-s.stopCh:
		s.mu.Unlock()
		return nil
	default:
		close(s.stopCh)
	}

	if s.listener != nil {
		if closeErr := s.listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			logging.LogSwallowedError(closeErr)
		}
	}
	if rmErr := fileutil.Remove(s.socketPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}
	s.mu.Unlock()

	// Wait for active client connections to finish with a capped deadline
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("overseer_ipc_drain", "drain active IPC connections on shutdown").
		StartSimple(func() {
			s.wg.Wait()
			close(done)
		})

	drainTimer := time.NewTimer(1 * time.Second)
	defer drainTimer.Stop()
	select {
	case <-done:
	case <-drainTimer.C:
	}
	return nil
}

func (s *IPCServer) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stopCh:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Transient accept error: back off briefly to avoid tight spin loop
			time.Sleep(50 * time.Millisecond)
			continue
		}

		s.wg.Add(1)
		goroutinelabels.NewGoroutine("overseer_ipc_conn", "handle client request on overseer domain socket").
			WithCleanup(s.wg.Done).
			StartSimple(func() {
				s.handleConnection(conn)
			})
	}
}

func (s *IPCServer) handleConnection(conn net.Conn) {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		logging.LogSwallowedError(err)
	}

	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		return
	}

	var req IPCRequest
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		if encErr := json.NewEncoder(conn).Encode(IPCResponse{
			Success: false,
			Error:   "invalid request envelope: " + err.Error(),
		}); encErr != nil {
			logging.LogSwallowedError(encErr)
		}
		return
	}

	resp := s.executeRequest(req)
	if encErr := json.NewEncoder(conn).Encode(resp); encErr != nil {
		logging.LogSwallowedError(encErr)
	}
}

func (s *IPCServer) executeRequest(req IPCRequest) IPCResponse {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	switch req.Action {
	case "status":
		return s.handleStatusRequest(req.Target)
	case "start", "enable":
		return s.handleLifecycleAction(ctx, req.Target, s.supervisor.Enable)
	case "stop", "disable":
		return s.handleLifecycleAction(ctx, req.Target, s.supervisor.Disable)
	case "restart":
		return s.handleRestartRequest(ctx, req.Target)
	case "shutdown":
		return s.handleShutdownRequest()
	case "add":
		return s.handleAddRequest(ctx, req.Spec)
	case "remove":
		return s.handleRemoveRequest(ctx, req.Target)
	default:
		return IPCResponse{Success: false, Error: "unknown action: " + req.Action}
	}
}

func (s *IPCServer) singleDaemonSuccessResponse(name string) IPCResponse {
	st, err := s.supervisor.GetStatus(name)
	if err != nil {
		logging.LogSwallowedError(err)
	}
	var list []DaemonStatus
	if st != nil {
		list = []DaemonStatus{*st}
	}
	return IPCResponse{Success: true, Daemons: list}
}

func (s *IPCServer) handleStatusRequest(target string) IPCResponse {
	if target != "" {
		st, err := s.supervisor.GetStatus(target)
		if err != nil {
			return IPCResponse{Success: false, Error: err.Error()}
		}
		return IPCResponse{Success: true, Daemons: []DaemonStatus{*st}}
	}
	return IPCResponse{Success: true, Daemons: s.supervisor.GetAllStatuses()}
}

func (s *IPCServer) handleLifecycleAction(ctx context.Context, target string, action func(context.Context, string) error) IPCResponse {
	if target == "" {
		return IPCResponse{Success: false, Error: "missing target daemon name"}
	}
	if _, ok := s.supervisor.registry.Get(target); !ok {
		return IPCResponse{Success: false, Error: "unknown daemon: " + target}
	}
	if err := action(ctx, target); err != nil {
		return IPCResponse{Success: false, Error: err.Error()}
	}
	return s.singleDaemonSuccessResponse(target)
}

func (s *IPCServer) handleRestartRequest(ctx context.Context, target string) IPCResponse {
	if target == "" {
		if err := s.supervisor.RestartAll(ctx); err != nil {
			return IPCResponse{Success: false, Error: err.Error()}
		}
		return IPCResponse{Success: true, Daemons: s.supervisor.GetAllStatuses()}
	}
	if _, ok := s.supervisor.registry.Get(target); !ok {
		return IPCResponse{Success: false, Error: "unknown daemon: " + target}
	}
	if err := s.supervisor.Restart(ctx, target); err != nil {
		return IPCResponse{Success: false, Error: err.Error()}
	}
	return s.singleDaemonSuccessResponse(target)
}

func (s *IPCServer) handleShutdownRequest() IPCResponse {
	s.mu.Lock()
	handler := s.onShutdown
	s.mu.Unlock()
	if handler != nil {
		goroutinelabels.NewGoroutine("overseer_ipc_shutdown", "trigger graceful overseer shutdown from IPC").
			StartSimple(handler)
	} else {
		goroutinelabels.NewGoroutine("overseer_ipc_shutdown_sup", "stop supervisor on IPC shutdown").
			StartSimple(func() {
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer stopCancel()
				if err := s.supervisor.Stop(stopCtx); err != nil {
					logging.LogSwallowedError(err)
				}
			})
	}
	return IPCResponse{Success: true}
}

func (s *IPCServer) handleAddRequest(ctx context.Context, spec *DaemonSpec) IPCResponse {
	if spec == nil || spec.Name == "" {
		return IPCResponse{Success: false, Error: "missing daemon specification or name"}
	}
	if err := s.supervisor.AddDaemon(ctx, spec); err != nil {
		return IPCResponse{Success: false, Error: err.Error()}
	}
	return s.singleDaemonSuccessResponse(spec.Name)
}

func (s *IPCServer) handleRemoveRequest(ctx context.Context, target string) IPCResponse {
	if target == "" {
		return IPCResponse{Success: false, Error: "missing target daemon name"}
	}
	if err := s.supervisor.RemoveDaemon(ctx, target); err != nil {
		return IPCResponse{Success: false, Error: err.Error()}
	}
	return IPCResponse{Success: true}
}

// IPCClient facilitates communication with a running Overseer IPCServer.
type IPCClient struct {
	socketPath string
}

// NewIPCClient initializes an IPC client pointing to the domain socket.
func NewIPCClient(socketPath string) *IPCClient {
	return &IPCClient{socketPath: socketPath}
}

// Send dispatches an IPCRequest and returns the IPCResponse.
func (c *IPCClient) Send(ctx context.Context, req IPCRequest) (*IPCResponse, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, errfmt.Newf("dial overseer socket %s", c.socketPath).Wrap(err)
	}
	defer conn.Close()

	b, err := json.Marshal(req)
	if err != nil {
		return nil, errfmt.Newf("marshal request").Wrap(err)
	}
	b = append(b, '\n')

	if _, err := conn.Write(b); err != nil {
		return nil, errfmt.Newf("write to socket").Wrap(err)
	}

	var resp IPCResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return nil, errfmt.Newf("decode response").Wrap(err)
	}

	return &resp, nil
}

// IsRunning tests if an overseer instance is currently responding on the socket.
func (c *IPCClient) IsRunning() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	resp, err := c.Send(ctx, IPCRequest{Action: "status"})
	return err == nil && resp != nil && resp.Success
}
