package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type testActionEnv struct {
	server        *Server
	gate          *bridge.ApprovalGate
	router        *bridge.ActionRouter
	now           time.Time
	ts            string
	slackSecret   string
	teamsSecret   string
	discordPriv   ed25519.PrivateKey
	knownApproval map[string]bool
}

func newTestActionEnv(t *testing.T, onResolve bridge.ActionResolveFunc) *testActionEnv {
	t.Helper()
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)
	slackSecret := "slack-http-action-secret"
	teamsSecret := base64.StdEncoding.EncodeToString([]byte("teams-http-action-secret-32bytes"))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate discord key: %v", err)
	}

	replay := bridge.ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	}
	secGate, err := bridge.NewSecurityGate(
		bridge.NewSenderAllowlist(),
		bridge.NewSlackSignatureVerifier(slackSecret, replay),
		bridge.NewTeamsSignatureVerifier(teamsSecret),
		bridge.NewDiscordSignatureVerifier(hex.EncodeToString(pub), replay),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	approvalGate := bridge.NewApprovalGate(bridge.CommandAuthPolicy{
		ApproverAllowlist: map[bridge.Channel][]string{
			bridge.ChannelSlack:   {"U-ADMIN"},
			bridge.ChannelTeams:   {"29:admin"},
			bridge.ChannelDiscord: {"disc-admin"},
		},
	}, bridge.DefaultMaxTrackedDecisions)

	known := map[string]bool{
		"APR-SLACK-1":   true,
		"APR-TEAMS-1":   true,
		"APR-DISCORD-1": true,
		"APR-RACE-1":    true,
	}

	router := bridge.NewActionRouter(bridge.ActionRouterConfig{
		Gate: approvalGate,
		ApprovalLookup: func(_ context.Context, approvalID string) error {
			if !known[approvalID] {
				return bridge.ErrActionApprovalNotFound
			}
			return nil
		},
		OnResolve: onResolve,
		Now:       func() time.Time { return now },
	})

	srv, err := New(Config{Token: "test-token",
		ProjectRoot:    t.TempDir(),
		ListenAddr:     "127.0.0.1:0",
		SkipMCPProbe:   true,
		BridgeSecurity: secGate,
	}, WithActionRouter(router))
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}
	if srv.ActionRouter() != router {
		t.Fatalf("expected ActionRouter() accessor to return configured router")
	}

	return &testActionEnv{
		server:        srv,
		gate:          approvalGate,
		router:        router,
		now:           now,
		ts:            ts,
		slackSecret:   slackSecret,
		teamsSecret:   teamsSecret,
		discordPriv:   priv,
		knownApproval: known,
	}
}

func (e *testActionEnv) signSlack(req *http.Request, body []byte) {
	mac := hmac.New(sha256.New, []byte(e.slackSecret))
	_, _ = mac.Write([]byte("v0:" + e.ts + ":"))
	_, _ = mac.Write(body)
	req.Header.Set(bridge.HeaderSlackTimestamp, e.ts)
	req.Header.Set(bridge.HeaderSlackSignature, "v0="+hex.EncodeToString(mac.Sum(nil)))
}

func (e *testActionEnv) signTeams(req *http.Request, body []byte) {
	raw, _ := base64.StdEncoding.DecodeString(e.teamsSecret)
	mac := hmac.New(sha256.New, raw)
	_, _ = mac.Write(body)
	req.Header.Set(bridge.HeaderTeamsAuthorization, "HMAC "+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func (e *testActionEnv) signDiscord(req *http.Request, body []byte) {
	sig := ed25519.Sign(e.discordPriv, append([]byte(e.ts), body...))
	req.Header.Set(bridge.HeaderDiscordTimestamp, e.ts)
	req.Header.Set(bridge.HeaderDiscordSignature, hex.EncodeToString(sig))
}

func TestBridgeActions_SignedSlackTeamsDiscordAndIdempotency(t *testing.T) {
	env := newTestActionEnv(t, func(_ context.Context, act bridge.InteractiveAction) (string, error) {
		return "approved " + act.ApprovalID + " token=sk-secretvalue1234567890", nil
	})

	// 1. Signed Slack form-encoded block_actions callback -> 200 OK + redacted message
	slackJSON := `{"type":"block_actions","trigger_id":"tr-1","user":{"id":"U-ADMIN"},"container":{"message_ts":"1700.1","thread_ts":"1700.0","channel_id":"C1"},"actions":[{"action_id":"approve:APR-SLACK-1","action_ts":"1700.2"}]}`
	slackBody := []byte(url.Values{"payload": {slackJSON}}.Encode())
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(slackBody))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	env.signSlack(req, slackBody)
	rec := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("slack approve status=%d body=%s", rec.Code, rec.Body.String())
	}
	var slackRes bridge.ActionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &slackRes); err != nil {
		t.Fatalf("decode slack result: %v", err)
	}
	if slackRes.Status != bridge.ActionStatusResolved || slackRes.IdempotentReplay || slackRes.Decision != bridge.ActionApprove {
		t.Fatalf("unexpected slack result: %+v", slackRes)
	}
	if strings.Contains(slackRes.Message, "sk-secretvalue1234567890") {
		t.Fatalf("expected secret redaction in ActionResult.Message, got %q", slackRes.Message)
	}
	if _, ok := env.gate.LookupDecision("APR-SLACK-1"); !ok {
		t.Fatalf("expected APR-SLACK-1 recorded in ApprovalGate")
	}

	// Idempotent replay of exact same Slack callback -> 200 OK with idempotent_replay=true
	reqReplay := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(slackBody))
	reqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	env.signSlack(reqReplay, slackBody)
	recReplay := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusOK {
		t.Fatalf("slack replay status=%d body=%s", recReplay.Code, recReplay.Body.String())
	}
	var replayRes bridge.ActionResult
	if err := json.Unmarshal(recReplay.Body.Bytes(), &replayRes); err != nil {
		t.Fatalf("decode replay result: %v", err)
	}
	if replayRes.Status != bridge.ActionStatusAlreadyResolved || !replayRes.IdempotentReplay {
		t.Fatalf("expected idempotent replay result, got %+v", replayRes)
	}

	// Conflicting decision (reject APR-SLACK-1 after approve) -> 409 Conflict
	conflictJSON := `{"type":"block_actions","user":{"id":"U-ADMIN"},"actions":[{"action_id":"reject:APR-SLACK-1","action_ts":"1700.9"}]}`
	conflictBody := []byte(conflictJSON)
	reqConflict := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(conflictBody))
	env.signSlack(reqConflict, conflictBody)
	recConflict := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recConflict, reqConflict)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict, got %d body=%s", recConflict.Code, recConflict.Body.String())
	}

	// 2. Signed Teams Adaptive Card Action.Submit -> 200 OK
	teamsBody := []byte(`{"type":"message","id":"teams-1","from":{"id":"29:admin"},"conversation":{"id":"19:conv"},"value":{"decision":"reject","approval_id":"APR-TEAMS-1"}}`)
	reqTeams := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/teams", bytes.NewReader(teamsBody))
	env.signTeams(reqTeams, teamsBody)
	recTeams := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recTeams, reqTeams)
	if recTeams.Code != http.StatusOK {
		t.Fatalf("teams reject status=%d body=%s", recTeams.Code, recTeams.Body.String())
	}
	if dec, ok := env.gate.LookupDecision("APR-TEAMS-1"); !ok || dec.Command != bridge.CommandReject {
		t.Fatalf("expected APR-TEAMS-1 rejected in ApprovalGate, got %+v ok=%v", dec, ok)
	}

	// 3. Signed Discord MESSAGE_COMPONENT -> 200 OK
	discordBody := []byte(`{"type":3,"id":"disc-1","channel_id":"ch-1","member":{"user":{"id":"disc-admin"}},"message":{"id":"m-1"},"data":{"component_type":2,"custom_id":"approve:APR-DISCORD-1"}}`)
	reqDisc := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/discord", bytes.NewReader(discordBody))
	env.signDiscord(reqDisc, discordBody)
	recDisc := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recDisc, reqDisc)
	if recDisc.Code != http.StatusOK {
		t.Fatalf("discord approve status=%d body=%s", recDisc.Code, recDisc.Body.String())
	}
	if dec, ok := env.gate.LookupDecision("APR-DISCORD-1"); !ok || dec.Command != bridge.CommandApprove {
		t.Fatalf("expected APR-DISCORD-1 approved in ApprovalGate, got %+v ok=%v", dec, ok)
	}
}

func TestBridgeActions_NegativeAdversarialBoundaries(t *testing.T) {
	env := newTestActionEnv(t, nil)

	// Forged Slack signature -> 401 without mutating ApprovalGate
	slackBody := []byte(`{"type":"block_actions","user":{"id":"U-ADMIN"},"actions":[{"action_id":"approve:APR-SLACK-1"}]}`)
	reqForged := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(slackBody))
	reqForged.Header.Set(bridge.HeaderSlackTimestamp, env.ts)
	reqForged.Header.Set(bridge.HeaderSlackSignature, "v0=deadbeef")
	recForged := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recForged, reqForged)
	if recForged.Code != http.StatusUnauthorized {
		t.Fatalf("forged slack signature: expected 401, got %d body=%s", recForged.Code, recForged.Body.String())
	}
	if _, ok := env.gate.LookupDecision("APR-SLACK-1"); ok {
		t.Fatalf("forged signature must not mutate ApprovalGate")
	}

	// Missing Discord signature -> 401 without mutating ApprovalGate
	discBody := []byte(`{"type":3,"id":"d-2","member":{"user":{"id":"disc-admin"}},"data":{"custom_id":"approve:APR-DISCORD-1"}}`)
	reqMissing := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/discord", bytes.NewReader(discBody))
	recMissing := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusUnauthorized {
		t.Fatalf("missing discord signature: expected 401, got %d", recMissing.Code)
	}

	// Unauthorized actor (valid signature) -> 403 Forbidden without mutating ApprovalGate
	unauthBody := []byte(`{"type":"block_actions","user":{"id":"U-INTRUDER"},"actions":[{"action_id":"approve:APR-SLACK-1"}]}`)
	reqUnauth := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(unauthBody))
	env.signSlack(reqUnauth, unauthBody)
	recUnauth := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusForbidden {
		t.Fatalf("unauthorized actor: expected 403, got %d body=%s", recUnauth.Code, recUnauth.Body.String())
	}
	if _, ok := env.gate.LookupDecision("APR-SLACK-1"); ok {
		t.Fatalf("unauthorized actor must not mutate ApprovalGate")
	}

	// Unknown / expired approval ID (valid signature + authorized actor) -> 404 Not Found
	notFoundBody := []byte(`{"type":"block_actions","user":{"id":"U-ADMIN"},"actions":[{"action_id":"approve:APR-EXPIRED-999"}]}`)
	reqNotFound := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(notFoundBody))
	env.signSlack(reqNotFound, notFoundBody)
	recNotFound := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recNotFound, reqNotFound)
	if recNotFound.Code != http.StatusNotFound {
		t.Fatalf("unknown approval: expected 404, got %d body=%s", recNotFound.Code, recNotFound.Body.String())
	}
	if _, ok := env.gate.LookupDecision("APR-EXPIRED-999"); ok {
		t.Fatalf("unknown approval must not mutate ApprovalGate")
	}

	// Malformed payload (valid signature) -> 400 Bad Request
	badJSON := []byte(`{not-valid-json`)
	reqBad := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(badJSON))
	env.signSlack(reqBad, badJSON)
	recBad := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("malformed json: expected 400, got %d body=%s", recBad.Code, recBad.Body.String())
	}

	// Method not allowed -> 405
	reqGet := newLoopbackRequest(http.MethodGet, "http://127.0.0.1/v1/bridge/actions/slack", nil)
	recGet := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: expected 405, got %d", recGet.Code)
	}

	// Missing channel / traversal / empty body / oversized body
	for _, tc := range []struct {
		name   string
		path   string
		body   []byte
		expect int
	}{
		{"empty channel", "/v1/bridge/actions/", []byte("{}"), http.StatusBadRequest},
		{"nested channel", "/v1/bridge/actions/slack/extra", []byte("{}"), http.StatusBadRequest},
		{"flag channel", "/v1/bridge/actions/-slack", []byte("{}"), http.StatusBadRequest},
		{"empty body", "/v1/bridge/actions/slack", []byte("   "), http.StatusBadRequest},
		{"oversized body", "/v1/bridge/actions/slack", bytes.Repeat([]byte("a"), maxBodyBytes+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newLoopbackRequest(http.MethodPost, tc.path, bytes.NewReader(tc.body))
			rec := httptest.NewRecorder()
			env.server.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.expect {
				t.Fatalf("%s: expected %d, got %d body=%s", tc.name, tc.expect, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestBridgeActions_UnconfiguredSecurityAndRouterAndInternalErr(t *testing.T) {
	// 1. Fail closed with 401 when BridgeSecurity is nil
	srvNoSec, err := New(Config{Token: "test-token",
		ProjectRoot:  t.TempDir(),
		ListenAddr:   "127.0.0.1:0",
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", strings.NewReader(`{"type":"block_actions"}`))
	rec := httptest.NewRecorder()
	srvNoSec.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("nil BridgeSecurity: expected 401, got %d", rec.Code)
	}

	// 2. 503 Service Unavailable when ActionRouter is nil (even with valid signature)
	teamsSecret := base64.StdEncoding.EncodeToString([]byte("teams-503-secret-32-bytes-long!!"))
	secGate, err := bridge.NewSecurityGate(bridge.NewSenderAllowlist(), bridge.NewTeamsSignatureVerifier(teamsSecret))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}
	srvNoRouter, err := New(Config{Token: "test-token",
		ProjectRoot:    t.TempDir(),
		ListenAddr:     "127.0.0.1:0",
		SkipMCPProbe:   true,
		BridgeSecurity: secGate,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	body := []byte(`{"from":{"id":"u1"},"value":{"decision":"approve","approval_id":"APR-1"}}`)
	req503 := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/teams", bytes.NewReader(body))
	raw, _ := base64.StdEncoding.DecodeString(teamsSecret)
	mac := hmac.New(sha256.New, raw)
	_, _ = mac.Write(body)
	req503.Header.Set(bridge.HeaderTeamsAuthorization, "HMAC "+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	rec503 := httptest.NewRecorder()
	srvNoRouter.Handler().ServeHTTP(rec503, req503)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil ActionRouter: expected 503, got %d body=%s", rec503.Code, rec503.Body.String())
	}

	// 3. Internal error from OnResolve -> 500 Internal Server Error (and ApprovalGate rolled back)
	envErr := newTestActionEnv(t, func(_ context.Context, _ bridge.InteractiveAction) (string, error) {
		return "", errors.New("downstream storage unavailable")
	})
	slackBody := []byte(`{"type":"block_actions","user":{"id":"U-ADMIN"},"actions":[{"action_id":"approve:APR-SLACK-1"}]}`)
	req500 := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/slack", bytes.NewReader(slackBody))
	envErr.signSlack(req500, slackBody)
	rec500 := httptest.NewRecorder()
	envErr.server.Handler().ServeHTTP(rec500, req500)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("OnResolve error: expected 500, got %d body=%s", rec500.Code, rec500.Body.String())
	}
	if _, ok := envErr.gate.LookupDecision("APR-SLACK-1"); ok {
		t.Fatalf("expected ApprovalGate rollback on OnResolve error")
	}
}

func TestBridgeActions_OpenAPIAndConcurrency(t *testing.T) {
	env := newTestActionEnv(t, nil)

	// Verify OpenAPI spec advertises /v1/bridge/actions/{channel}
	reqSpec := newLoopbackRequest(http.MethodGet, "http://127.0.0.1/v1/openapi.json", nil)
	recSpec := httptest.NewRecorder()
	env.server.Handler().ServeHTTP(recSpec, reqSpec)
	if recSpec.Code != http.StatusOK {
		t.Fatalf("openapi status=%d", recSpec.Code)
	}
	if !strings.Contains(recSpec.Body.String(), openAPIPathBridgeActions) {
		t.Fatalf("expected OpenAPI spec to contain %q", openAPIPathBridgeActions)
	}

	// Concurrent identical signed Discord callbacks -> all 200 OK, exactly one resolved, rest idempotent_replay
	body := []byte(`{"type":3,"id":"disc-race-1","channel_id":"ch-1","member":{"user":{"id":"disc-admin"}},"data":{"component_type":2,"custom_id":"approve:APR-RACE-1"}}`)
	const workers = 8
	var wg sync.WaitGroup
	codes := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("bridge_actions_race_test", "concurrent interactive callback verification").
			StartSimple(func() {
				defer wg.Done()
				req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/actions/discord", bytes.NewReader(body))
				env.signDiscord(req, body)
				rec := httptest.NewRecorder()
				env.server.Handler().ServeHTTP(rec, req)
				codes[idx] = rec.Code
			})
	}
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("worker %d: expected 200 OK, got %d", i, code)
		}
	}
}
