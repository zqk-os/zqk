package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func marshalTestJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func doAuthedJSON(h http.Handler, method, target, token string, body []byte) *httptest.ResponseRecorder {
	var r *bytes.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	var req *http.Request
	if r != nil {
		req = newLoopbackRequest(method, target, r)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = newLoopbackRequest(method, target, nil)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// writeStubWakeScripts installs a no-op shell wake membrane so peer_wake.attempted can be true
// under a TempDir project root (production scripts are not copied into the fixture).
func writeStubWakeScripts(t *testing.T, root string) {
	t.Helper()
	dir := paths.ScriptsDirPath(root)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	for _, name := range []string{"wake-agy.sh", "wake-peer-tpm-02.sh"} {
		p := filepath.Join(dir, name)
		if err := fileutil.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func newFeedTestHandler(t *testing.T, feedID, token string) http.Handler {
	t.Helper()
	root := setupFeedTestRoot(t, feedID)
	srv, err := New(Config{ProjectRoot: root, Token: token, AllowArbitraryAgentID: true, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return srv.Handler()
}

func newDefaultTestServer(t *testing.T) *Server {
	t.Helper()
	srv, err := New(Config{Token: "test-token", ProjectRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return srv
}

func decodeTestJSONMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	return out
}

func TestServer_SteerAckPending(t *testing.T) {
	// Serialized (no t.Parallel): overrides process-global PeerAckAwaitFire hook.
	prev := agentfeed.SetPeerAckAwaitFire(func(a agentfeed.PeerAckAwait) error { return nil })
	t.Cleanup(func() { agentfeed.SetPeerAckAwaitFire(prev) })
	h := newFeedTestHandler(t, "AGF-http", "secret")

	// Unauthorized & Health
	if rr := doAuthedJSON(h, http.MethodPost, pathFeedSteer, "", []byte(`{"message":"x"}`)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rr.Code)
	}
	if rr := doAuthedJSON(h, http.MethodGet, pathHealth, "", nil); rr.Code != http.StatusOK {
		t.Fatalf("health: %d", rr.Code)
	}

	// Steer
	body := marshalTestJSON(t, map[string]any{
		"message":               "ATTN peer: via http",
		objects.FieldKeyAgentID: "coord",
		"to_agent_id":           "worker-1",
		"await_peer_ack":        true,
	})
	rr := doAuthedJSON(h, http.MethodPost, pathFeedSteer, "secret", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("steer: %d %s", rr.Code, rr.Body.String())
	}
	steerOut := decodeTestJSONMap(t, rr.Body.Bytes())
	eventID, ok := steerOut["event_id"].(string)
	if !ok || eventID == "" {
		t.Fatalf("missing event_id: %v", steerOut)
	}
	if steerOut["sender"] != agentfeed.FeedSenderHTTPAPI {
		t.Fatalf("sender=%v", steerOut["sender"])
	}
	if wakeInfo, ok := steerOut["peer_wake"].(map[string]any); !ok || wakeInfo["attempted"] != true {
		t.Fatalf("expected peer_wake with attempted=true in steer output, got: %v", steerOut["peer_wake"])
	}

	// Pending for worker
	if rr = doAuthedJSON(h, http.MethodGet, pathFeedPending+"?agent_id=worker-1", "secret", nil); rr.Code != http.StatusOK {
		t.Fatalf("pending: %d %s", rr.Code, rr.Body.String())
	}

	// Ack
	ackBody := marshalTestJSON(t, map[string]any{
		"in_reply_to":              eventID,
		objects.FieldKeyAgentID:    "worker-1",
		objects.FieldKeyPersonaRef: "PER-TEST",
		objects.FieldKeySummary:    "got it",
	})
	if rr = doAuthedJSON(h, http.MethodPost, pathFeedAck, "secret", ackBody); rr.Code != http.StatusOK {
		t.Fatalf("ack: %d %s", rr.Code, rr.Body.String())
	}
}

func seedRaceSteersAndAwaits(t *testing.T, root string, count int) []string {
	t.Helper()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        "AGF-http-race",
	}); err != nil {
		t.Fatalf("WriteAgentChatChannelConfig: %v", err)
	}
	steerIDs := make([]string, count)
	for i := range count {
		ev, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
			ProjectRoot: root,
			Message:     fmt.Sprintf("race check %d", i),
			AgentID:     "tpm-race",
			ToAgentID:   "worker-race",
			Sender:      agentfeed.FeedSenderHumanSteer,
			EventType:   agentfeed.FeedEventTypeSteering,
		})
		if err != nil {
			t.Fatalf("AppendEvent(%d): %v", i, err)
		}
		if _, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
			EventID:     ev.EventID,
			FromAgentID: "tpm-race",
			ToAgentID:   "worker-race",
			Action:      agentfeed.AwaitActionWake,
		}); err != nil {
			t.Fatalf("RegisterPeerAckAwait(%d): %v", i, err)
		}
		steerIDs[i] = ev.EventID
	}
	return steerIDs
}

func TestServer_ConcurrentAckAndAwaitHookSwap(t *testing.T) {
	// Serialized (no t.Parallel): swaps process-global PeerAckAwaitFire concurrently with HTTP acks.
	root := t.TempDir()
	var fired atomic.Int64
	prev := agentfeed.SetPeerAckAwaitFire(func(agentfeed.PeerAckAwait) error {
		fired.Add(1)
		return nil
	})
	t.Cleanup(func() { agentfeed.SetPeerAckAwaitFire(prev) })

	const count = 8
	steerIDs := seedRaceSteersAndAwaits(t, root, count)

	srv, err := New(Config{ProjectRoot: root, Token: "race-secret", AllowArbitraryAgentID: true, SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	var wg sync.WaitGroup
	errCh := make(chan error, count+1)
	goroutinelabels.NewGoroutine("httpapi_await_hook_swapper", "swap PeerAckAwaitFire concurrently with HTTP ack").
		WithWaitGroup(&wg).
		StartSimple(func() {
			cb := func(agentfeed.PeerAckAwait) error {
				fired.Add(1)
				return nil
			}
			for i := range 64 {
				if i%2 == 0 {
					agentfeed.SetPeerAckAwaitFire(nil)
				} else {
					agentfeed.SetPeerAckAwaitFire(cb)
				}
				runtime.Gosched()
			}
		})

	for _, eventID := range steerIDs {
		ackPayload := marshalTestJSON(t, map[string]any{
			"in_reply_to":              eventID,
			objects.FieldKeyAgentID:    "worker-race",
			objects.FieldKeyPersonaRef: "PER-TEST",
			objects.FieldKeySummary:    "concurrent ack",
		})
		goroutinelabels.NewGoroutine("httpapi_concurrent_ack", "POST /v1/feed/ack concurrently").
			WithWaitGroup(&wg).
			StartSimple(func() {
				rr := doAuthedJSON(h, http.MethodPost, pathFeedAck, "race-secret", ackPayload)
				if rr.Code != http.StatusOK {
					errCh <- fmt.Errorf("ack status=%d body=%s", rr.Code, rr.Body.String())
				}
			})
	}

	wg.Wait()
	close(errCh)
	for ackErr := range errCh {
		t.Fatalf("concurrent ack failure: %v", ackErr)
	}
}

func TestServer_Wake(t *testing.T) {
	t.Parallel()
	h := newFeedTestHandler(t, "AGF-wake", "secret")

	// 401 without auth
	wakeBody := marshalTestJSON(t, map[string]any{
		"message":               "wake peer",
		objects.FieldKeyAgentID: "coord",
	})
	if rr := doAuthedJSON(h, http.MethodPost, pathFeedWake, "", wakeBody); rr.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 without auth, got %d", rr.Code)
	}

	// 200 with auth
	rr := doAuthedJSON(h, http.MethodPost, pathFeedWake, "secret", wakeBody)
	if rr.Code != http.StatusOK {
		t.Fatalf("wake: want 200, got %d %s", rr.Code, rr.Body.String())
	}
	wakeOut := decodeTestJSONMap(t, rr.Body.Bytes())
	if wakeInfo, ok := wakeOut["peer_wake"].(map[string]any); !ok || wakeInfo["attempted"] != true {
		t.Fatalf("expected peer_wake with attempted=true in wake output, got: %v", wakeOut["peer_wake"])
	}
}

func TestServer_OpenAPI(t *testing.T) {
	t.Parallel()
	rr := doAuthedJSON(newDefaultTestServer(t).Handler(), http.MethodGet, pathOpenAPI, "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("openapi: want 200, got %d %s", rr.Code, rr.Body.String())
	}
	res := decodeTestJSONMap(t, rr.Body.Bytes())
	if res["openapi"] != "3.0.3" {
		t.Errorf("want openapi 3.0.3, got %v", res["openapi"])
	}
}

func TestServer_RequiresProjectRoot(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestServer_TLSConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{Token: "test-token",
		ProjectRoot: root,
		TLSCertFile: "/tmp/cert.pem",
		TLSKeyFile:  "/tmp/key.pem",
	})
	if err != nil {
		t.Fatalf("New TLS: %v", err)
	}
	if srv.cfg.TLSCertFile != "/tmp/cert.pem" || srv.cfg.TLSKeyFile != "/tmp/key.pem" {
		t.Errorf("TLS config not retained: %v", srv.cfg)
	}
}

func TestServer_Timeouts(t *testing.T) {
	t.Parallel()
	httpSrv := newDefaultTestServer(t).HTTPServer()
	if httpSrv == nil {
		t.Fatal("expected non-nil http.Server")
	}
	if httpSrv.ReadHeaderTimeout <= 0 {
		t.Errorf("expected ReadHeaderTimeout > 0, got %v", httpSrv.ReadHeaderTimeout)
	}
	if httpSrv.ReadTimeout <= 0 {
		t.Errorf("expected ReadTimeout > 0, got %v", httpSrv.ReadTimeout)
	}
	if httpSrv.WriteTimeout <= 0 {
		t.Errorf("expected WriteTimeout > 0, got %v", httpSrv.WriteTimeout)
	}
	if httpSrv.IdleTimeout <= 0 {
		t.Errorf("expected IdleTimeout > 0, got %v", httpSrv.IdleTimeout)
	}
}

func TestServer_NonLoopback_RejectsUnauthenticated(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// Non-loopback without token/TLS must fail
	if _, err := New(Config{ProjectRoot: root, ListenAddr: "0.0.0.0:8787"}); err == nil {
		t.Fatal("expected error binding to 0.0.0.0 without token and TLS (F-SEC-005)")
	}
	// Non-loopback with token and TLS succeeds
	if _, err := New(Config{
		ProjectRoot: root,
		ListenAddr:  "0.0.0.0:8787",
		Token:       "secret",
		TLSCertFile: "/tmp/cert.pem",
		TLSKeyFile:  "/tmp/key.pem",
	}); err != nil {
		t.Fatalf("expected success with token and TLS on 0.0.0.0: %v", err)
	}
}
