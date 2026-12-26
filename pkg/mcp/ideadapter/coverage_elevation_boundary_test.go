package ideadapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type boundaryTransport struct {
	mu      sync.Mutex
	readFn  func(call int, reader *bufio.Reader) ([]byte, *mcp.MessageFormat, error)
	writeFn func(call int, writer *bufio.Writer, data []byte, format *mcp.MessageFormat) error
	reads   int
	writes  int
}

func (b *boundaryTransport) ReadMessage(reader *bufio.Reader) ([]byte, *mcp.MessageFormat, error) {
	b.mu.Lock()
	b.reads++
	call := b.reads
	fn := b.readFn
	b.mu.Unlock()
	if fn == nil {
		return nil, nil, io.EOF
	}
	return fn(call, reader)
}

func (b *boundaryTransport) WriteMessage(writer *bufio.Writer, data []byte, format *mcp.MessageFormat) error {
	b.mu.Lock()
	b.writes++
	call := b.writes
	fn := b.writeFn
	b.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(call, writer, data, format)
}

func newBoundaryAdapter(t *testing.T, timeout, heartbeat time.Duration) *Adapter {
	t.Helper()
	logger := logging.GetLoggerFromProfile("system")
	cfg := DefaultConfig()
	cfg.DaemonTCP = "127.0.0.1:1"
	cfg.RequestTimeout = timeout
	cfg.HeartbeatInterval = heartbeat
	adapter := New(cfg, logger)
	t.Cleanup(func() { adapter.session.Close() })
	return adapter
}

func newBoundarySession(t *testing.T, timeout, heartbeat time.Duration, xport mcp.Transport) *daemonSession {
	t.Helper()
	cfg := DefaultConfig()
	cfg.RequestTimeout = timeout
	cfg.HeartbeatInterval = heartbeat
	sess := newDaemonSession(cfg, logging.GetLoggerFromProfile("system"))
	t.Cleanup(func() { sess.Close() })
	var sink bytes.Buffer
	sess.writer = bufio.NewWriter(&sink)
	if xport != nil {
		sess.xport = xport
	}
	return sess
}

func resolvePendingRPC(sess *daemonSession, rawReq []byte, resp json.RawMessage, closeOnly bool) error {
	var req struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rawReq, &req); err != nil {
		return err
	}
	sess.pendingMu.Lock()
	ch, ok := sess.pending[req.ID]
	if ok {
		delete(sess.pending, req.ID)
	}
	sess.pendingMu.Unlock()
	if ok {
		if !closeOnly {
			ch <- resp
		}
		close(ch)
	}
	return nil
}

func closeBoundaryPipe(t *testing.T, c1, c2 net.Conn) {
	t.Helper()
	t.Cleanup(func() {
		for _, conn := range []net.Conn{c1, c2} {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				t.Errorf("close pipe conn: %v", err)
			}
		}
	})
}

func TestAdapter_NewWhitespaceDaemonTCPAndDecodeJSONRPCID(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	adapter := New(Config{DaemonTCP: "   \t  "}, logger)
	t.Cleanup(func() { adapter.session.Close() })

	if adapter.cfg.DaemonTCP != mcp.DefaultDaemonTCP {
		t.Fatalf("expected whitespace DaemonTCP to default to %q, got %q", mcp.DefaultDaemonTCP, adapter.cfg.DaemonTCP)
	}
	if got := decodeJSONRPCID(json.RawMessage("not-valid-json")); got != nil {
		t.Fatalf("expected nil for invalid JSON id, got %v", got)
	}
	if got := decodeJSONRPCID(json.RawMessage("null")); got != nil {
		t.Fatalf("expected nil for null JSON id, got %v", got)
	}
	if got := decodeJSONRPCID(json.RawMessage(`"req-42"`)); got != "req-42" {
		t.Fatalf("expected string id req-42, got %v", got)
	}
}

func TestAdapter_RunMalformedWriteErrorHandleErrorAndReadError(t *testing.T) {
	var out bytes.Buffer
	adapter := newBoundaryAdapter(t, 50*time.Millisecond, 50*time.Millisecond).WithStdio(strings.NewReader(""), &out)
	adapter.stdioXport = &boundaryTransport{
		readFn: func(call int, _ *bufio.Reader) ([]byte, *mcp.MessageFormat, error) {
			switch call {
			case 1:
				adapter.queueMu.RLock()
				if adapter.queue != nil {
					adapter.queue.MarkInactive()
				}
				adapter.queueMu.RUnlock()
				return nil, nil, mcp.ErrMalformedJSON
			case 2:
				return []byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`), &mcp.MessageFormat{IsRawJSON: true}, nil
			default:
				return nil, nil, errors.New("synthetic stdio transport fault")
			}
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	err := adapter.Run(ctx)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "ide-adapter read stdio") || !strings.Contains(err.Error(), "synthetic stdio transport fault") {
		t.Fatalf("expected wrapped stdio read error, got %v", err)
	}
}

func attachBoundaryQueue(adapter *Adapter) (*bytes.Buffer, *bufio.Writer, *mcp.MessageFormat, *mcp.MessageQueue) {
	var out bytes.Buffer
	writer := bufio.NewWriter(&out)
	format := &mcp.MessageFormat{IsRawJSON: true}
	queue := mcp.NewMessageQueue(writer, format, mcp.DefaultQueueConfig())
	adapter.queue = queue
	return &out, writer, format, queue
}

func TestAdapter_ClosedNotifyChannelAndDisconnectedMessageHandlers(t *testing.T) {
	adapter := newBoundaryAdapter(t, 50*time.Millisecond, 50*time.Millisecond)
	adapter.session.Close()

	close(adapter.session.notifyCh)
	adapter.forwardDaemonNotifications(t.Context())

	out, writer, format, queue := attachBoundaryQueue(adapter)

	if err := adapter.handleIDEMessage(t.Context(), writer, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), format); err != nil {
		queue.Stop()
		t.Fatalf("handleIDEMessage(initialized) err = %v", err)
	}
	if err := adapter.handleIDEMessage(t.Context(), writer, []byte(`{"jsonrpc":"2.0","id":11,"method":"custom/unknown"}`), format); err != nil {
		queue.Stop()
		t.Fatalf("handleIDEMessage(unknown method) err = %v", err)
	}
	if err := adapter.handleInitialize(t.Context(), writer, format, json.RawMessage(`12`), json.RawMessage(`{"protocolVersion":123}`)); err != nil {
		queue.Stop()
		t.Fatalf("handleInitialize(bad params + closed daemon) err = %v", err)
	}
	if err := adapter.forwardRPC(t.Context(), writer, format, json.RawMessage(`13`), methodToolsList, json.RawMessage(`{}`)); err != nil {
		queue.Stop()
		t.Fatalf("forwardRPC(daemon unavailable) err = %v", err)
	}

	queue.Stop()
	rendered := out.String()
	for _, want := range []string{"Method not found: custom/unknown", defaultProtocolVersion, "MCP daemon unavailable"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected output to contain %q, got %q", want, rendered)
		}
	}
}

func TestAdapter_ForwardRPCInvalidDaemonJSONResponse(t *testing.T) {
	adapter := newBoundaryAdapter(t, time.Second, 50*time.Millisecond)
	clientConn, serverConn := net.Pipe()
	closeBoundaryPipe(t, clientConn, serverConn)

	adapter.session.mu.Lock()
	adapter.session.conn = clientConn
	adapter.session.reader = bufio.NewReader(clientConn)
	adapter.session.writer = bufio.NewWriter(clientConn)
	adapter.session.alive.Store(true)
	adapter.session.initialized.Store(true)
	adapter.session.subscribed.Store(true)
	adapter.session.mu.Unlock()

	responderDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test.ideadapter.invalid_daemon_json", "inject non-object daemon payload").StartSimple(func() {
		line, err := bufio.NewReader(serverConn).ReadBytes('\n')
		if err != nil {
			responderDone <- err
			return
		}
		responderDone <- resolvePendingRPC(adapter.session, line, json.RawMessage(`not-json-object`), false)
	})

	out, writer, format, queue := attachBoundaryQueue(adapter)

	err := adapter.forwardRPC(t.Context(), writer, format, json.RawMessage(`21`), methodToolsList, json.RawMessage(`{}`))
	queue.Stop()
	if err != nil {
		t.Fatalf("forwardRPC(invalid daemon JSON) err = %v", err)
	}
	if respErr := <-responderDone; respErr != nil {
		t.Fatalf("responder goroutine error: %v", respErr)
	}
	if !strings.Contains(out.String(), "Invalid daemon response") {
		t.Fatalf("expected Invalid daemon response in output, got %q", out.String())
	}
}

func TestDaemonSession_InitializeErrorAndNotifyFallback(t *testing.T) {
	t.Run("rejects unparseable error envelope", func(t *testing.T) {
		var sess *daemonSession
		xport := &boundaryTransport{
			writeFn: func(_ int, _ *bufio.Writer, data []byte, _ *mcp.MessageFormat) error {
				return resolvePendingRPC(sess, data, json.RawMessage(`{"jsonrpc":"2.0","id":1,"error":"not-an-object"}`), false)
			},
		}
		sess = newBoundarySession(t, time.Second, time.Second, xport)

		if err := sess.initialize(t.Context()); err == nil || !strings.Contains(err.Error(), "parse initialize response") {
			t.Fatalf("expected parse initialize response error, got %v", err)
		}
	})

	t.Run("swallows initialized notification write failure", func(t *testing.T) {
		var sess *daemonSession
		xport := &boundaryTransport{
			writeFn: func(call int, _ *bufio.Writer, data []byte, _ *mcp.MessageFormat) error {
				if call == 2 {
					return errors.New("notify write error")
				}
				return resolvePendingRPC(sess, data, json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{}}`), false)
			},
		}
		sess = newBoundarySession(t, time.Second, time.Second, xport)

		if err := sess.initialize(t.Context()); err != nil {
			t.Fatalf("expected initialize to swallow notification write error, got %v", err)
		}
		if !sess.initialized.Load() {
			t.Fatal("expected initialized flag to be true")
		}
	})
}

func TestDaemonSession_SubscribeCallNotifyAndTimeoutBoundaries(t *testing.T) {
	sess := newBoundarySession(t, 0, time.Second, &boundaryTransport{})

	if _, err := sess.call(t.Context(), methodPing, make(chan int)); err == nil || !strings.Contains(err.Error(), "marshal ping") {
		t.Fatalf("expected call marshal error, got %v", err)
	}
	if err := sess.notify(t.Context(), methodInitializedNotification, make(chan int)); err == nil {
		t.Fatal("expected notify marshal error, got nil")
	}

	timeoutCtx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancel()
	if _, err := sess.call(timeoutCtx, "slow/op", map[string]any{}); err == nil || !strings.Contains(err.Error(), "daemon slow/op timed out") {
		t.Fatalf("expected deadline timeout error, got %v", err)
	}

	sess.alive.Store(true)
	sess.subscribed.Store(false)
	sess.writer = nil
	sess.ensureSubscribe()
	if sess.subscribed.Load() {
		t.Fatal("expected subscribed to remain false after write failure")
	}
}

func TestDaemonSession_ReadLoopNilInvalidAndDropBoundaries(t *testing.T) {
	sess := newBoundarySession(t, time.Second, time.Second, nil)
	sess.readLoopConn(nil, nil, nil)

	for len(sess.notifyCh) < cap(sess.notifyCh) {
		sess.notifyCh <- []byte(`{"jsonrpc":"2.0","method":"fill"}`)
	}

	c1, c2 := net.Pipe()
	closeBoundaryPipe(t, c1, c2)

	xport := &boundaryTransport{
		readFn: func(call int, _ *bufio.Reader) ([]byte, *mcp.MessageFormat, error) {
			switch call {
			case 1:
				return []byte("{not-json"), &mcp.MessageFormat{IsRawJSON: true}, nil
			case 2:
				return []byte(`{"jsonrpc":"2.0","method":"events/overflow"}`), &mcp.MessageFormat{IsRawJSON: true}, nil
			default:
				return nil, nil, io.EOF
			}
		},
	}

	sess.readLoopConn(c1, bufio.NewReader(c1), xport)
	if len(sess.notifyCh) != cap(sess.notifyCh) {
		t.Fatalf("expected notifyCh to remain full after drop, len=%d cap=%d", len(sess.notifyCh), cap(sess.notifyCh))
	}
}

func TestDaemonSession_HeartbeatLoopShutdownGuard(t *testing.T) {
	sess := newBoundarySession(t, time.Second, 2*time.Millisecond, nil)
	sess.alive.Store(true)
	sess.writer = nil
	sess.lifeCancel()

	loopCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	sess.HeartbeatLoop(loopCtx)

	if sess.heartbeatTicks.Load() < 1 {
		t.Fatal("expected at least one heartbeat tick before lifeCtx exit")
	}
}

func TestDaemonSession_HeartbeatLoopPendingGuard(t *testing.T) {
	guarded := make(chan struct{}, 1)
	var sess *daemonSession
	xport := &boundaryTransport{
		writeFn: func(_ int, _ *bufio.Writer, data []byte, _ *mcp.MessageFormat) error {
			if err := resolvePendingRPC(sess, data, nil, true); err != nil {
				return err
			}
			sess.pendingMu.Lock()
			sess.pending[88888] = make(chan json.RawMessage, 1)
			sess.pendingMu.Unlock()
			select {
			case guarded <- struct{}{}:
			default:
			}
			return nil
		},
	}
	sess = newBoundarySession(t, time.Second, 2*time.Millisecond, xport)
	sess.alive.Store(true)

	loopCtx, loopCancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("test.ideadapter.hb_pending_guard", "verify heartbeat pending guard").StartSimple(func() {
		defer close(done)
		sess.HeartbeatLoop(loopCtx)
	})

	select {
	case <-guarded:
	case <-time.After(2 * time.Second):
		loopCancel()
		<-done
		t.Fatal("timed out waiting for heartbeat pending guard")
	}

	testkit.Eventually(t, 2*time.Second, time.Millisecond, func() bool {
		return sess.heartbeatTicks.Load() >= 2
	})

	loopCancel()
	<-done

	if !sess.alive.Load() {
		t.Fatal("expected session to remain alive when pending RPC existed during failed ping")
	}
}

func TestDiagf_OpenFileFailureBoundary(t *testing.T) {
	t.Cleanup(func() {
		SetDiagLogRoot("")
	})

	root := t.TempDir()
	diagFileAsDir := filepath.Join(paths.MCPDirPath(root), paths.MCPLogsDir, ideAdapterDiagFile)
	if err := fileutil.MkdirAll(diagFileAsDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll diagFileAsDir: %v", err)
	}

	SetDiagLogRoot(root)
	diagf("should fail to open directory as log file: %d", 1)

	info, err := fileutil.Stat(diagFileAsDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected directory at %s to remain intact, info=%v err=%v", diagFileAsDir, info, err)
	}
}
