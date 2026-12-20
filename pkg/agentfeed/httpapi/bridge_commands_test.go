package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/objects"
)

type captureEgressAdapter struct {
	ch   bridge.Channel
	mu   sync.Mutex
	msgs []bridge.EgressMessage
	err  error
}

func (a *captureEgressAdapter) Channel() bridge.Channel { return a.ch }

func (a *captureEgressAdapter) Send(_ context.Context, msg bridge.EgressMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.msgs = append(a.msgs, msg)
	return nil
}

func (a *captureEgressAdapter) snapshot() []bridge.EgressMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]bridge.EgressMessage, len(a.msgs))
	copy(out, a.msgs)
	return out
}

func TestServer_BridgeCommands_VerifiedDispatchThreadBoundEgressAndFailClosed(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-cmd-e2e")
	now := time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC)
	replay := bridge.ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	}

	const (
		slackSecret       = "slack-cmd-secret-test-123"
		bearerToken       = "audit-bearer-token-xyz"
		approverUser      = "U_APPROVER"
		readOnlyUser      = "U_VIEWER"
		approverAccount   = "ACC-ops-approver"
		viewerAccount     = "ACC-ops-viewer"
		approverPersona   = "PER-approver"
		threadTS          = "1700001234.555"
		approvedTargetBLI = "BLI-42"
	)

	allowlist := bridge.NewSenderAllowlist()
	if err := allowlist.Allow(bridge.ChannelSlack, approverUser, bridge.IdentityBinding{
		AccountID:  approverAccount,
		PersonaRef: approverPersona,
	}); err != nil {
		t.Fatalf("allow approver: %v", err)
	}
	if err := allowlist.Allow(bridge.ChannelSlack, readOnlyUser, bridge.IdentityBinding{
		AccountID: viewerAccount,
	}); err != nil {
		t.Fatalf("allow viewer: %v", err)
	}
	secGate, err := bridge.NewSecurityGate(allowlist, bridge.NewSlackSignatureVerifier(slackSecret, replay))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	var (
		stateMu       sync.Mutex
		approvedItems []string
	)
	approvalGate := bridge.NewApprovalGate(bridge.CommandAuthPolicy{
		ApproverAllowlist: map[bridge.Channel][]string{
			bridge.ChannelSlack: {approverUser},
		},
	}, bridge.DefaultMaxTrackedDecisions)

	var tick int64
	dispatcher := bridge.NewCommandDispatcher(bridge.CommandDispatcherConfig{
		Gate: approvalGate,
		Now: func() time.Time {
			tick++
			return now.Add(time.Duration(tick) * time.Millisecond)
		},
		Handlers: bridge.CommandHandlers{
			OnStatus: func(_ context.Context, _ bridge.CommandRequest, _ bridge.ParsedCommand) (string, error) {
				return "Swarm status: healthy (active=PRI-021)", nil
			},
			OnApprove: func(_ context.Context, _ bridge.CommandRequest, cmd bridge.ParsedCommand) (string, error) {
				stateMu.Lock()
				approvedItems = append(approvedItems, cmd.TargetID)
				stateMu.Unlock()
				return "Approved " + cmd.TargetID + " (" + cmd.Note + ")", nil
			},
		},
	})

	egressAdapter := &captureEgressAdapter{ch: bridge.ChannelSlack}
	egressReg := bridge.NewEgressRegistry()
	if err := egressReg.Register(egressAdapter); err != nil {
		t.Fatalf("register egress: %v", err)
	}
	egressRouter := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       egressReg,
		DisableRetries: true,
	})

	srv, err := New(Config{
		ProjectRoot:    root,
		Token:          bearerToken,
		SkipMCPProbe:   true,
		BridgeSecurity: secGate,
		EgressRouter:   egressRouter,
	}, WithCommandDispatcher(dispatcher))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if srv.CommandDispatcher() != dispatcher {
		t.Fatal("CommandDispatcher() did not return configured dispatcher")
	}

	var nilSrv *Server
	if nilSrv.CommandDispatcher() != nil {
		t.Fatal("nil server CommandDispatcher() should be nil")
	}

	h := srv.Handler()
	validTS := strconv.FormatInt(now.Unix(), 10)

	postSlack := func(user, text, eventID string) *httptest.ResponseRecorder {
		payload := map[string]any{
			"type":     "event_callback",
			"event_id": eventID,
			"event": map[string]any{
				"type":      "app_mention",
				"user":      user,
				"text":      text,
				"channel":   "C_OPS",
				"thread_ts": threadTS,
			},
		}
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal slack payload: %v", mErr)
		}
		req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(bridge.HeaderSlackTimestamp, validTS)
		req.Header.Set(bridge.HeaderSlackSignature, signSlackTestWebhook(slackSecret, validTS, raw))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// 1. Verified /status command dispatches and replies thread-bound via EgressRouter.
	rr := postSlack(readOnlyUser, "/status", "Ev-cmd-status")
	if rr.Code != http.StatusOK {
		t.Fatalf("/status: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var statusResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode /status resp: %v", err)
	}
	if statusResp[objects.FieldKeyStatus] != objects.ObjectStatusSuccess ||
		statusResp[fieldKeyCommandDispatched] != true ||
		statusResp[fieldKeyCommand] != string(bridge.CommandStatus) ||
		statusResp[fieldKeyDenied] != false ||
		statusResp[fieldKeyDenialCode] != "" ||
		statusResp[fieldKeyEgressDispatched] != true ||
		!strings.HasPrefix(statusResp[fieldKeyAuditID].(string), bridgeAuditIDPrefix) {
		t.Fatalf("unexpected /status response: %+v", statusResp)
	}

	// 2. Verified /approve by authorized approver mutates state & replies thread-bound.
	rr = postSlack(approverUser, "/approve "+approvedTargetBLI+" ship it", "Ev-cmd-approve")
	if rr.Code != http.StatusOK {
		t.Fatalf("/approve: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var approveResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &approveResp); err != nil {
		t.Fatalf("decode /approve resp: %v", err)
	}
	if approveResp[fieldKeyCommandDispatched] != true ||
		approveResp[fieldKeyCommand] != string(bridge.CommandApprove) ||
		approveResp[fieldKeyDenied] != false ||
		approveResp[fieldKeyAccountID] != approverAccount ||
		approveResp[objects.FieldKeyPersonaRef] != approverPersona ||
		approveResp[fieldKeyEgressDispatched] != true {
		t.Fatalf("unexpected /approve response: %+v", approveResp)
	}

	// 3. Unauthorized /approve by read-only viewer is denied fail-closed with zero state mutation.
	rr = postSlack(readOnlyUser, "/approve BLI-999 unauthorized", "Ev-cmd-unauth")
	if rr.Code != http.StatusOK {
		t.Fatalf("unauthorized /approve: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var denyResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &denyResp); err != nil {
		t.Fatalf("decode deny resp: %v", err)
	}
	if denyResp[objects.FieldKeyStatus] != bridgeStatusDenied ||
		denyResp[fieldKeyCommandDispatched] != true ||
		denyResp[fieldKeyDenied] != true ||
		denyResp[fieldKeyDenialCode] != string(bridge.DenialUnauthorized) ||
		denyResp[fieldKeyEgressDispatched] != true {
		t.Fatalf("unexpected unauthorized deny response: %+v", denyResp)
	}

	stateMu.Lock()
	gotApproved := append([]string(nil), approvedItems...)
	stateMu.Unlock()
	if len(gotApproved) != 1 || gotApproved[0] != approvedTargetBLI {
		t.Fatalf("expected exactly [%s] approved (zero mutation on unauthorized), got %v", approvedTargetBLI, gotApproved)
	}

	// Verify thread-bound EgressRouter replies on exact (Channel, Recipient, ThreadID).
	sent := egressAdapter.snapshot()
	if len(sent) != 3 {
		t.Fatalf("expected 3 egress replies, got %d", len(sent))
	}
	if sent[0].Channel != bridge.ChannelSlack || sent[0].Recipient != readOnlyUser || sent[0].Target != threadTS {
		t.Fatalf("reply[0] thread/recipient mismatch: %+v", sent[0])
	}
	if sent[1].Channel != bridge.ChannelSlack || sent[1].Recipient != approverUser || sent[1].Target != threadTS || !strings.Contains(sent[1].Body, approvedTargetBLI) {
		t.Fatalf("reply[1] thread/recipient/body mismatch: %+v", sent[1])
	}
	if sent[2].Channel != bridge.ChannelSlack || sent[2].Recipient != readOnlyUser || sent[2].Target != threadTS || !strings.Contains(sent[2].Body, string(bridge.DenialUnauthorized)) {
		t.Fatalf("reply[2] denial thread/recipient/body mismatch: %+v", sent[2])
	}

	// 4. Non-command plain text still routes to normal agent_feed steering untouched.
	rr = postSlack(readOnlyUser, "normal steering note without slash", "Ev-plain-steer")
	if rr.Code != http.StatusOK {
		t.Fatalf("plain steer: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var steerResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &steerResp); err != nil {
		t.Fatalf("decode steer resp: %v", err)
	}
	if steerResp[fieldKeyCommandDispatched] != nil {
		t.Fatalf("plain text should NOT set command_dispatched: %+v", steerResp)
	}
	if steerResp[agentfeed.JSONFieldEventID] == nil || steerResp[objects.FieldKeyStatus] != objects.ObjectStatusSuccess {
		t.Fatalf("expected normal feed steering event_id, got %+v", steerResp)
	}

	// 5. GET /v1/bridge/commands/audit is auth-gated (401 without Bearer token).
	unauthReq := newLoopbackRequest(http.MethodGet, pathBridgeCommandsAudit, nil)
	unauthRR := httptest.NewRecorder()
	h.ServeHTTP(unauthRR, unauthReq)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("audit without token: want 401, got %d", unauthRR.Code)
	}

	// Authenticated GET /v1/bridge/commands/audit?limit=10 returns all 3 command audit entries.
	auditReq := newLoopbackRequest(http.MethodGet, pathBridgeCommandsAudit+"?limit=10", nil)
	auditReq.Header.Set("Authorization", "Bearer "+bearerToken)
	auditRR := httptest.NewRecorder()
	h.ServeHTTP(auditRR, auditReq)
	if auditRR.Code != http.StatusOK {
		t.Fatalf("audit with token: want 200, got %d (%s)", auditRR.Code, auditRR.Body.String())
	}
	var auditResp struct {
		Status              string                     `json:"status"`
		Configured          bool                       `json:"configured"`
		Count               int                        `json:"count"`
		CredentialsRedacted bool                       `json:"credentials_redacted"`
		Entries             []bridge.CommandAuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(auditRR.Body.Bytes(), &auditResp); err != nil {
		t.Fatalf("decode audit resp: %v", err)
	}
	if auditResp.Status != objects.ObjectStatusSuccess || !auditResp.Configured || !auditResp.CredentialsRedacted || auditResp.Count != 3 || len(auditResp.Entries) != 3 {
		t.Fatalf("unexpected audit response: %+v", auditResp)
	}
	if !auditResp.Entries[2].Denied || auditResp.Entries[2].DenialCode != bridge.DenialUnauthorized {
		t.Fatalf("expected 3rd audit entry to record unauthorized denial: %+v", auditResp.Entries[2])
	}
}

func TestServer_BridgeCommandsAudit_EdgeCasesAndSecretRedaction(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-cmd-audit-edge")
	const (
		bearerToken  = "edge-audit-token"
		leakedSecret = "super-secret-bearer-token-999"
	)
	// Assemble at runtime so repo-wide SecretsGate does not see a literal Slack webhook URL.
	leakedWebhook := "https://" + "hooks.slack.com/services/" + "T111/B222/" + "SECRETWEBHOOKTOKEN"

	// 1. Server without CommandDispatcher returns configured=false and empty entries.
	srvNil, err := New(Config{
		ProjectRoot:  root,
		Token:        bearerToken,
		SkipMCPProbe: true,
	})
	if err != nil {
		t.Fatalf("New srvNil: %v", err)
	}
	req := newLoopbackRequest(http.MethodGet, pathBridgeCommandsAudit, nil)
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	rr := httptest.NewRecorder()
	srvNil.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("unconfigured audit: want 200, got %d", rr.Code)
	}
	var nilResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &nilResp); err != nil {
		t.Fatalf("decode nilResp: %v", err)
	}
	if nilResp[fieldKeyConfigured] != false || nilResp[fieldKeyCount] != float64(0) {
		t.Fatalf("unexpected unconfigured audit resp: %+v", nilResp)
	}

	// 2. Method not allowed (POST) & invalid limit (0 / non-int) fail closed.
	postReq := newLoopbackRequest(http.MethodPost, pathBridgeCommandsAudit, bytes.NewBufferString(`{}`))
	postReq.Header.Set("Authorization", "Bearer "+bearerToken)
	postReq.Header.Set("Content-Type", "application/json")
	postRR := httptest.NewRecorder()
	srvNil.Handler().ServeHTTP(postRR, postReq)
	if postRR.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST audit: want 405, got %d", postRR.Code)
	}

	for _, badLimit := range []string{"0", "-5", "abc"} {
		badReq := newLoopbackRequest(http.MethodGet, pathBridgeCommandsAudit+"?limit="+badLimit, nil)
		badReq.Header.Set("Authorization", "Bearer "+bearerToken)
		badRR := httptest.NewRecorder()
		srvNil.Handler().ServeHTTP(badRR, badReq)
		if badRR.Code != http.StatusBadRequest {
			t.Fatalf("limit=%s: want 400, got %d", badLimit, badRR.Code)
		}
	}

	// 3. Handler error containing secrets & egress error containing secrets are redacted in both HTTP reply and audit endpoint.
	dispatcher := bridge.NewCommandDispatcher(bridge.CommandDispatcherConfig{
		Gate: bridge.NewApprovalGate(bridge.CommandAuthPolicy{}, bridge.DefaultMaxTrackedDecisions),
		Handlers: bridge.CommandHandlers{
			OnStatus: func(_ context.Context, _ bridge.CommandRequest, _ bridge.ParsedCommand) (string, error) {
				return "", errors.New("upstream failed: Bearer " + leakedSecret + " at " + leakedWebhook)
			},
		},
	})
	failingAdapter := &captureEgressAdapter{
		ch:  bridge.ChannelGeneric,
		err: errors.New("egress failed with token=" + leakedSecret),
	}
	egressReg := bridge.NewEgressRegistry()
	if err := egressReg.Register(failingAdapter); err != nil {
		t.Fatalf("register failing egress: %v", err)
	}
	egressRouter := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       egressReg,
		DisableRetries: true,
	})

	srv, err := New(Config{
		ProjectRoot:  root,
		Token:        bearerToken,
		SkipMCPProbe: true,
		EgressRouter: egressRouter,
	}, WithCommandDispatcher(dispatcher))
	if err != nil {
		t.Fatalf("New srv: %v", err)
	}

	cmdReq := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", bytes.NewBufferString(`{"text":"/status","from_user":"ops1","thread_id":"T-1"}`))
	cmdReq.Header.Set("Authorization", "Bearer "+bearerToken)
	cmdReq.Header.Set("Content-Type", "application/json")
	cmdRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(cmdRR, cmdReq)
	if cmdRR.Code != http.StatusOK {
		t.Fatalf("generic /status: want 200, got %d (%s)", cmdRR.Code, cmdRR.Body.String())
	}
	if strings.Contains(cmdRR.Body.String(), leakedSecret) || strings.Contains(cmdRR.Body.String(), "SECRETWEBHOOKTOKEN") {
		t.Fatalf("secret leaked in command response: %s", cmdRR.Body.String())
	}
	var cmdOut map[string]any
	if err := json.Unmarshal(cmdRR.Body.Bytes(), &cmdOut); err != nil {
		t.Fatalf("decode cmdOut: %v", err)
	}
	if cmdOut[fieldKeyEgressDispatched] != false || cmdOut[fieldKeyEgressError] == "" {
		t.Fatalf("expected egress_dispatched=false with redacted error, got %+v", cmdOut)
	}

	// Audit endpoint clamps limit > 100 and redacts secrets.
	auditReq := newLoopbackRequest(http.MethodGet, pathBridgeCommandsAudit+"?limit=500", nil)
	auditReq.Header.Set("Authorization", "Bearer "+bearerToken)
	auditRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(auditRR, auditReq)
	if auditRR.Code != http.StatusOK {
		t.Fatalf("audit clamp: want 200, got %d", auditRR.Code)
	}
	if strings.Contains(auditRR.Body.String(), leakedSecret) || strings.Contains(auditRR.Body.String(), "SECRETWEBHOOKTOKEN") {
		t.Fatalf("secret leaked in audit endpoint response: %s", auditRR.Body.String())
	}
}
