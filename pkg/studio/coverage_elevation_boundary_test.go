// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type staticAddr string

func (a staticAddr) Network() string { return "tcp" }
func (a staticAddr) String() string  { return string(a) }

type stubInvalidAddrListener struct{}

func (stubInvalidAddrListener) Accept() (net.Conn, error) { return nil, errors.New("closed") }
func (stubInvalidAddrListener) Close() error              { return nil }
func (stubInvalidAddrListener) Addr() net.Addr            { return staticAddr("no-port-separator") }

type scriptedFlusherWriter struct {
	mu           sync.Mutex
	header       http.Header
	body         bytes.Buffer
	writeCount   int
	failOnWrite  int
	onWriteEvent func(count int)
}

func (w *scriptedFlusherWriter) Header() http.Header {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *scriptedFlusherWriter) WriteHeader(int) {}

func (w *scriptedFlusherWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writeCount++
	count := w.writeCount
	fail := w.failOnWrite > 0 && count == w.failOnWrite
	cb := w.onWriteEvent
	if !fail {
		w.body.Write(p)
	}
	w.mu.Unlock()
	if cb != nil {
		cb(count)
	}
	if fail {
		return 0, errors.New("simulated write failure")
	}
	return len(p), nil
}

func (w *scriptedFlusherWriter) Flush() {}

func startAndCleanupStudioServer(t *testing.T, srv *Server) {
	t.Helper()
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})
}

func newTestStudioServer(t *testing.T) *Server {
	t.Helper()
	srv, root := setupTestStudio(t)
	if root == "" {
		t.Fatal("expected non-empty studio test root")
	}
	return srv
}

func TestCoverageElevation_SecurityHostOriginPortAndMeta(t *testing.T) {
	t.Parallel()

	srv := NewServer(t.TempDir())
	srv.listener = stubInvalidAddrListener{}
	if port := srv.boundPort(); port != "" {
		t.Fatalf("expected empty boundPort for invalid listener addr, got %q", port)
	}
	srv.listener = nil

	startAndCleanupStudioServer(t, srv)

	if srv.isAllowedHost("") {
		t.Error("expected empty Host to be rejected")
	}
	if srv.isAllowedHost("127.0.0.1:1") {
		t.Error("expected mismatched Host port to be rejected")
	}
	if srv.isAllowedOrigin("://malformed-url") {
		t.Error("expected malformed Origin URL to be rejected")
	}
	if srv.isAllowedOrigin("ftp://127.0.0.1") {
		t.Error("expected non-http(s) Origin scheme to be rejected")
	}
	if srv.isAllowedOrigin("http://127.0.0.1:1") {
		t.Error("expected mismatched Origin port to be rejected")
	}

	if got := injectStudioTokenMeta("<html></html>", ""); got != "<html></html>" {
		t.Fatalf("expected unchanged HTML for empty token, got %q", got)
	}
	bare := injectStudioTokenMeta("<div>bare</div>", "tok-123")
	if !strings.HasPrefix(bare, `<meta name="zqk-studio-token" content="tok-123">`) {
		t.Fatalf("expected prepended meta tag when </head> is absent, got %q", bare)
	}
}

func TestCoverageElevation_ServerLifecycleMethodGuardsAndWriteErrors(t *testing.T) {
	t.Parallel()

	srv := newTestStudioServer(t)
	startAndCleanupStudioServer(t, srv)

	// Second Start must fail closed.
	if err := srv.Start("127.0.0.1:0"); err == nil {
		t.Fatal("expected error calling Start on already started server")
	}

	// Listen error and StartWithPortFallback exhausted range on occupied port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close listener: %v", closeErr)
		}
	})
	busyAddr := ln.Addr().String()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	srv2 := NewServer(t.TempDir())
	if err := srv2.Start(busyAddr); err == nil {
		t.Fatalf("expected listen error on occupied addr %s", busyAddr)
	}
	if _, err := srv2.StartWithPortFallback("127.0.0.1", busyPort, busyPort); err == nil {
		t.Fatalf("expected port fallback error when port %d is occupied", busyPort)
	}

	// Non-GET/HEAD rejected on read-only JSON handlers.
	for _, tc := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/health", srv.handleHealth},
		{"/api/graph", srv.handleGraph},
		{"/api/objects", srv.handleObjects},
	} {
		rec := httptest.NewRecorder()
		tc.handler(rec, httptest.NewRequest(http.MethodPost, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 405", tc.path, rec.Code)
		}
	}

	// writeStudioBytes logs and swallows ResponseWriter write errors cleanly.
	failWriter := &scriptedFlusherWriter{failOnWrite: 1}
	writeStudioBytes(failWriter, []byte("hello"))

	// /index.html serves dashboard HTML.
	recIdx := httptest.NewRecorder()
	srv.handleDashboard(recIdx, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if recIdx.Code != http.StatusOK {
		t.Fatalf("GET /index.html = %d, want 200", recIdx.Code)
	}
}

func TestCoverageElevation_EventsStreamWriteFailureAndPulse(t *testing.T) {
	t.Parallel()
	srv := newTestStudioServer(t)

	// 1. Initial write error returns immediately without entering loop.
	failInit := &scriptedFlusherWriter{failOnWrite: 1}
	srv.handleEvents(failInit, httptest.NewRequest(http.MethodGet, "/api/events", nil))

	// 2. Pulse write succeeds then cancels context deterministically; parallel subtest hits pulse write error.
	t.Run("pulse_then_cancel", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := &scriptedFlusherWriter{
			onWriteEvent: func(count int) {
				if count >= 2 {
					cancel()
				}
			},
		}
		srv.handleEvents(w, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))
		if !strings.Contains(w.body.String(), "event: metrics") {
			t.Fatalf("expected metrics pulse event, got %q", w.body.String())
		}
	})

	t.Run("pulse_write_error", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w := &scriptedFlusherWriter{failOnWrite: 2}
		srv.handleEvents(w, httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx))
		if w.writeCount < 2 {
			t.Fatalf("expected at least 2 write attempts, got %d", w.writeCount)
		}
	})
}

func TestCoverageElevation_InboxLimitClampCorrespondenceAndAckPaths(t *testing.T) {
	t.Parallel()
	srv, root := setupTestStudio(t)

	// 1. limit > maxInboxLimit clamps cleanly.
	recClamp := httptest.NewRecorder()
	srv.handleInbox(recClamp, httptest.NewRequest(http.MethodGet, "/api/inbox?limit=99999", nil))
	if recClamp.Code != http.StatusOK {
		t.Fatalf("GET /api/inbox?limit=99999 = %d, want 200", recClamp.Code)
	}

	// 2. Append event addressed to default seat and register peer-ack await, then ACK with omitted agent_id.
	defaultSeat := agentfeed.DefaultPeerSeatIDs[0]
	ev, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "ATTN: default seat please ack",
		AgentID:     "peer-sender",
		ToAgentID:   defaultSeat,
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
		SelfACK:     true,
	})
	if err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if _, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID:     ev.EventID,
		FromAgentID: "peer-sender",
		ToAgentID:   defaultSeat,
		Action:      agentfeed.AwaitActionWake,
		WakeMessage: "wake",
	}); err != nil {
		t.Fatalf("RegisterPeerAckAwait: %v", err)
	}

	ackBody, err := json.Marshal(InboxAckRequest{InReplyTo: ev.EventID})
	if err != nil {
		t.Fatalf("marshal ackBody: %v", err)
	}
	recAck := httptest.NewRecorder()
	srv.handleInboxAck(recAck, newAuthorizedStudioPost(srv, "/api/inbox/ack", ackBody))
	if recAck.Code != http.StatusOK || !strings.Contains(recAck.Body.String(), `"status":"success"`) {
		t.Fatalf("expected 200 success for default-seat ack, got %d %s", recAck.Code, recAck.Body.String())
	}

	// 3. Corrupt chat channel config forces LoadCorrespondence error (logged with non-nil logger).
	corruptRoot := t.TempDir()
	cfgDir := filepath.Join(corruptRoot, ".zqk", "logs", "ide-hooks")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "channel.json"), []byte("{corrupt"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt channel.json: %v", err)
	}
	badCfgSrv := NewServer(corruptRoot)
	recErr := httptest.NewRecorder()
	badCfgSrv.handleInbox(recErr, httptest.NewRequest(http.MethodGet, "/api/inbox?agent_id=operator", nil))
	if recErr.Code != http.StatusOK {
		t.Fatalf("expected graceful 200 on correspondence read warning, got %d", recErr.Code)
	}
}

func TestCoverageElevation_InboxAckAndRespondFaultPaths(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// 1. projectRoot as regular file forces AppendPeerAck and AppendEvent errors -> 400.
	badRootFile := filepath.Join(tmpDir, "file-as-root")
	if err := fileutil.WriteFile(badRootFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write badRootFile: %v", err)
	}
	badSrv := NewServer(badRootFile)

	recAckErr := httptest.NewRecorder()
	badSrv.handleInboxAck(recAckErr, newAuthorizedStudioPost(badSrv, "/api/inbox/ack", []byte(`{"in_reply_to":"EV-1","agent_id":"peer-1"}`)))
	if recAckErr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on AppendPeerAck failure, got %d %s", recAckErr.Code, recAckErr.Body.String())
	}

	recRespErr := httptest.NewRecorder()
	badSrv.handleInboxRespond(recRespErr, newAuthorizedStudioPost(badSrv, "/api/inbox/respond", []byte(`{"to_agent_id":"peer-1","message":"hi","await_peer_ack":true}`)))
	if recRespErr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on AppendEvent failure, got %d %s", recRespErr.Code, recRespErr.Body.String())
	}

	// 2. Corrupt peer-ack-awaits store exercises CompletePeerAckAwaits & RegisterPeerAckAwait error paths.
	srv, root := setupTestStudio(t)
	evWarn, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "ATTN: peer-1 warn path",
		AgentID:     "peer-sender",
		ToAgentID:   "peer-1",
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
		SelfACK:     true,
	})
	if err != nil {
		t.Fatalf("AppendEvent evWarn: %v", err)
	}
	awaitsPath := paths.PeerAckAwaitsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(awaitsPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll awaits dir: %v", err)
	}
	if err := fileutil.WriteFile(awaitsPath, []byte("{corrupt-awaits"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt awaits: %v", err)
	}

	// handleInboxAck returns 400 when AppendPeerAck fails await completion on corrupt awaits store.
	warnAckPayload, err := json.Marshal(InboxAckRequest{InReplyTo: evWarn.EventID, AgentID: "peer-1"})
	if err != nil {
		t.Fatalf("marshal warnAckPayload: %v", err)
	}
	recAckWarn := httptest.NewRecorder()
	srv.handleInboxAck(recAckWarn, newAuthorizedStudioPost(srv, "/api/inbox/ack", warnAckPayload))
	if recAckWarn.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on corrupt awaits store during ack, got %d %s", recAckWarn.Code, recAckWarn.Body.String())
	}

	// handleInboxRespond with await_peer_ack=true fails RegisterPeerAckAwait -> 400.
	recRegErr := httptest.NewRecorder()
	srv.handleInboxRespond(recRegErr, newAuthorizedStudioPost(srv, "/api/inbox/respond", []byte(`{"to_agent_id":"peer-1","message":"hi","await_peer_ack":true}`)))
	if recRegErr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on RegisterPeerAckAwait failure, got %d %s", recRegErr.Code, recRegErr.Body.String())
	}

	// handleInboxRespond with valid await store and nonexistent in_reply_to logs AppendPeerAck warning and returns 200.
	srvClean := newTestStudioServer(t)
	warnReplyPayload, err := json.Marshal(InboxRespondRequest{
		ToAgentID:    "peer-1",
		Message:      "directed reply with unknown parent",
		InReplyTo:    "NONEXISTENT-EVENT-ID",
		AwaitPeerAck: true,
	})
	if err != nil {
		t.Fatalf("marshal warnReplyPayload: %v", err)
	}
	recReplyWarn := httptest.NewRecorder()
	srvClean.handleInboxRespond(recReplyWarn, newAuthorizedStudioPost(srvClean, "/api/inbox/respond", warnReplyPayload))
	if recReplyWarn.Code != http.StatusOK {
		t.Fatalf("expected 200 on reply with AppendPeerAck warning, got %d %s", recReplyWarn.Code, recReplyWarn.Body.String())
	}
}
