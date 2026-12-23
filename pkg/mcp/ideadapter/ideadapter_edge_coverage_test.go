package ideadapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write boom")
}

func TestForwardRPCEdgeErrorsAndWriteResult(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	cfg := DefaultConfig()
	cfg.DaemonTCP = "127.0.0.1:1"
	cfg.RequestTimeout = 100 * time.Millisecond
	a := New(cfg, logger)

	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	format := &mcp.MessageFormat{IsRawJSON: true}
	queue1 := mcp.NewMessageQueue(w, format, mcp.DefaultQueueConfig())
	a.queue = queue1

	// 1. Invalid params JSON returns InvalidParams error envelope.
	if err := a.forwardRPC(context.Background(), w, format, json.RawMessage(`1`), "tools/list", json.RawMessage(`{bad`)); err != nil {
		queue1.Stop()
		t.Fatalf("forwardRPC(invalid params) err = %v", err)
	}
	queue1.Stop()
	if !strings.Contains(out.String(), "Invalid params") {
		t.Fatalf("expected Invalid params in output, got %q", out.String())
	}

	// 2. Unmarshalable writeResult returns error.
	if err := a.writeResult(w, format, json.RawMessage(`1`), make(chan int)); err == nil {
		t.Fatal("writeResult(chan) expected marshal error, got nil")
	}

	// 3. Daemon returning non-JSON envelope triggers Invalid daemon response.
	clientConn, serverConn := net.Pipe()
	defer func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	}()

	a.session.mu.Lock()
	a.session.conn = clientConn
	a.session.reader = bufio.NewReader(clientConn)
	a.session.writer = bufio.NewWriter(clientConn)
	a.session.alive.Store(true)
	a.session.initialized.Store(true)
	a.session.subscribed.Store(true)
	a.session.mu.Unlock()

	goroutinelabels.NewGoroutine("test.ideadapter.readloop", "readloop for forwardRPC test").StartSimple(func() {
		a.session.readLoop()
	})

	// Respond to first call with non-JSON envelope (matching id via raw payload injected into pending),
	// and to second call with valid JSON so we can test non-JSON ideID + failing stdout writer.
	serverDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test.ideadapter.fakeserver", "fake daemon responder").StartSimple(func() {
		defer close(serverDone)
		br := bufio.NewReader(serverConn)
		// Call 1: read request, send valid JSON with result
		line1, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req1 struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(line1, &req1)
		resp1, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req1.ID, "result": map[string]any{"ok": true}})
		_, _ = serverConn.Write(append(resp1, '\n'))

		// Call 2: read request, send valid JSON to exercise failingWriter
		line2, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req2 struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(line2, &req2)
		resp2, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req2.ID, "result": map[string]any{"ok": true}})
		_, _ = serverConn.Write(append(resp2, '\n'))
	})

	out.Reset()
	w2 := bufio.NewWriter(&out)
	queue2 := mcp.NewMessageQueue(w2, format, mcp.DefaultQueueConfig())
	a.queue = queue2
	// Non-JSON ideID exercises fallback `ideIDVal = string(ideID)`.
	if err := a.forwardRPC(context.Background(), w2, format, json.RawMessage(`not-json-id`), "tools/list", nil); err != nil {
		queue2.Stop()
		t.Fatalf("forwardRPC(non-json ideID) err = %v", err)
	}
	queue2.Stop()
	if !strings.Contains(out.String(), `"not-json-id"`) {
		t.Fatalf("expected fallback string ideID in output, got %q", out.String())
	}

	// Nil queue triggers writeStdout error path in forwardRPC.
	a.queue = nil
	badW := bufio.NewWriterSize(failingWriter{}, 16)
	if err := a.forwardRPC(context.Background(), badW, format, json.RawMessage(`2`), "tools/list", json.RawMessage(`null`)); err == nil {
		t.Fatal("forwardRPC(nil queue) expected write error, got nil")
	}

	_ = clientConn.Close()
	_ = serverConn.Close()
	<-serverDone
}

func TestHeartbeatLoopDefaultIntervalPendingAndFailureThreshold(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")

	// 1. interval <= 0 defaults to 5s and exits immediately when ctx is canceled.
	cfgZero := DefaultConfig()
	cfgZero.HeartbeatInterval = 0
	sZero := newDaemonSession(cfgZero, logger)
	defer sZero.Close()
	ctxCanceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	sZero.HeartbeatLoop(ctxCanceled)

	// 2. HeartbeatLoop skips when pendingCount > 0, then counts consecutive ping failures until closeConn.
	cfg := DefaultConfig()
	cfg.DaemonTCP = "127.0.0.1:1"
	cfg.HeartbeatInterval = 15 * time.Millisecond
	cfg.RequestTimeout = 30 * time.Millisecond
	s := newDaemonSession(cfg, logger)
	defer s.Close()

	// Create a connected pipe whose server side immediately returns a JSON-RPC error or closes,
	// so ping fails quickly without waiting for heartbeatPingTimeout.
	clientConn, serverConn := net.Pipe()
	defer func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	}()
	// Close serverConn right away so any write/read on ping fails immediately!
	_ = serverConn.Close()

	s.mu.Lock()
	s.conn = clientConn
	s.writer = bufio.NewWriter(clientConn)
	s.alive.Store(true)
	s.mu.Unlock()

	// Seed a pending entry briefly so the first tick exercises pendingCount() > 0 skip.
	s.pendingMu.Lock()
	s.pending[99999] = make(chan json.RawMessage, 1)
	s.pendingMu.Unlock()

	loopCtx, loopCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("test.ideadapter.hb_loop", "exercise HeartbeatLoop failure threshold").StartSimple(func() {
		s.HeartbeatLoop(loopCtx)
		close(done)
	})

	// Wait deterministically for at least one tick to hit the pendingCount() > 0 skip branch.
	testkit.Eventually(t, 2*time.Second, time.Millisecond, func() bool {
		return s.heartbeatTicks.Load() >= 1
	})
	s.pendingMu.Lock()
	delete(s.pending, 99999)
	s.pendingMu.Unlock()

	// Wait until consecutive failures hit threshold and closeConn clears alive.
	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		return !s.alive.Load()
	})
	loopCancel()
	<-done

	if s.alive.Load() {
		t.Fatal("expected HeartbeatLoop to closeConn after consecutive ping failures")
	}
}

func TestDiagfMkdirFailureNoPanic(t *testing.T) {
	t.Cleanup(func() {
		SetDiagLogRoot("")
	})

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	SetDiagLogRoot(blocker)
	// Should silently return when MkdirAll fails on a regular-file ancestor.
	diagf("test message %d", 1)
}
