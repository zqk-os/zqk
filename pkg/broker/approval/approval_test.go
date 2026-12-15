package approval_test

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/broker/approval"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
)

const testHMACSecret = "zqk-test-callback-hmac-secret-v1"

type stubCapabilityAdapter struct {
	capability string
}

func (a *stubCapabilityAdapter) Capability() string {
	return a.capability
}

func (a *stubCapabilityAdapter) ValidateConstraints(req broker.BrokerRequest, constraints map[string]any) error {
	if allowedRepo, ok := constraints["repo"].(string); ok && allowedRepo != "" {
		if reqRepo, _ := req.Arguments["repo"].(string); reqRepo != allowedRepo {
			return fmt.Errorf("repo %q does not match allowed %q", reqRepo, allowedRepo)
		}
	}
	return nil
}

func (a *stubCapabilityAdapter) Execute(_ context.Context, req broker.BrokerRequest, grant guard.CapabilityGrant) (broker.AdapterOutput, error) {
	return broker.AdapterOutput{
		ExitCode: 0,
		Stdout:   fmt.Sprintf("executed %s/%s under %s", req.Capability, req.Operation, grant.ID),
	}, nil
}

func signTestCallback(cb approval.ApprovalCallback) string {
	mac := hmac.New(sha256.New, []byte(testHMACSecret))
	_, _ = mac.Write([]byte(cb.ApprovalID + "|" + cb.ActorID + "|" + string(cb.Decision) + "|" + string(cb.Channel)))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyTestCallback(_ context.Context, cb approval.ApprovalCallback) error {
	if strings.TrimSpace(cb.Signature) == "" {
		return errors.New("missing callback signature")
	}
	expected := signTestCallback(cb)
	if !hmac.Equal([]byte(cb.Signature), []byte(expected)) {
		return errors.New("invalid callback hmac signature")
	}
	return nil
}

type approvalTestHarness struct {
	t           *testing.T
	projectRoot string
	grantStore  *guard.CapabilityGrantStore
	signer      *guard.CapabilityGrantSigner
	auditLog    *broker.AuditLog
	privBroker  *broker.PrivilegedBroker
	bridge      *approval.CapabilityApprovalBridge
	nowMu       sync.Mutex
	now         time.Time
}

func newTestHarness(t *testing.T, approvers []string) *approvalTestHarness {
	t.Helper()
	root := t.TempDir()

	pub, priv, err := guard.GenerateEd25519KeyPair()
	if err != nil {
		t.Fatalf("generate ed25519 keypair: %v", err)
	}
	keyID := guard.Ed25519KeyID(pub)
	signer, err := guard.NewCapabilityGrantSigner(keyID, "operator-approver", priv)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	store, err := guard.NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{keyID: pub})
	if err != nil {
		t.Fatalf("new grant store: %v", err)
	}
	auditLog, err := broker.NewAuditLog(root)
	if err != nil {
		t.Fatalf("new audit log: %v", err)
	}
	pb, err := broker.NewPrivilegedBroker(store, auditLog)
	if err != nil {
		t.Fatalf("new privileged broker: %v", err)
	}
	if err := pb.RegisterAdapter(&stubCapabilityAdapter{capability: "container.build"}); err != nil {
		t.Fatalf("register adapter: %v", err)
	}

	h := &approvalTestHarness{
		t:           t,
		projectRoot: root,
		grantStore:  store,
		signer:      signer,
		auditLog:    auditLog,
		privBroker:  pb,
		now:         time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}

	apBridge, err := approval.NewCapabilityApprovalBridge(approval.Config{
		GrantStore:       store,
		Signer:           signer,
		AuditLog:         auditLog,
		AllowedApprovers: approvers,
		CallbackVerifier: verifyTestCallback,
		DefaultTTL:       10 * time.Minute,
		Now:              h.currentTime,
	})
	if err != nil {
		t.Fatalf("new capability approval bridge: %v", err)
	}
	h.bridge = apBridge
	return h
}

func (h *approvalTestHarness) currentTime() time.Time {
	h.nowMu.Lock()
	defer h.nowMu.Unlock()
	return h.now
}

func (h *approvalTestHarness) advanceTime(d time.Duration) {
	h.nowMu.Lock()
	defer h.nowMu.Unlock()
	h.now = h.now.Add(d)
}

func TestCapabilityApprovalBridge_FailClosedConfig(t *testing.T) {
	root := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	keyID := guard.Ed25519KeyID(pub)
	signer, _ := guard.NewCapabilityGrantSigner(keyID, "op", priv)
	store, _ := guard.NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{keyID: pub})
	auditLog, _ := broker.NewAuditLog(root)

	cases := []struct {
		name string
		cfg  approval.Config
	}{
		{
			name: "nil grant store fails closed",
			cfg: approval.Config{
				Signer:           signer,
				AuditLog:         auditLog,
				AllowedApprovers: []string{"U_APPROVER_1"},
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "nil signer fails closed",
			cfg: approval.Config{
				GrantStore:       store,
				AuditLog:         auditLog,
				AllowedApprovers: []string{"U_APPROVER_1"},
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "nil audit log fails closed",
			cfg: approval.Config{
				GrantStore:       store,
				Signer:           signer,
				AllowedApprovers: []string{"U_APPROVER_1"},
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "empty allowlist fails closed",
			cfg: approval.Config{
				GrantStore:       store,
				Signer:           signer,
				AuditLog:         auditLog,
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "wildcard-only allowlist fails closed",
			cfg: approval.Config{
				GrantStore:       store,
				Signer:           signer,
				AuditLog:         auditLog,
				AllowedApprovers: []string{"*", "  "},
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "wildcard-only channel allowlist fails closed",
			cfg: approval.Config{
				GrantStore: store,
				Signer:     signer,
				AuditLog:   auditLog,
				AllowedApproversByChannel: map[bridge.Channel][]string{
					bridge.ChannelSlack: {"*", " "},
				},
				CallbackVerifier: verifyTestCallback,
			},
		},
		{
			name: "nil callback verifier fails closed",
			cfg: approval.Config{
				GrantStore:       store,
				Signer:           signer,
				AuditLog:         auditLog,
				AllowedApprovers: []string{"U_APPROVER_1"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := approval.NewCapabilityApprovalBridge(tc.cfg); !errors.Is(err, approval.ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
		})
	}

	t.Run("defaults applied with channel-only allowlist", func(t *testing.T) {
		b, err := approval.NewCapabilityApprovalBridge(approval.Config{
			GrantStore: store,
			Signer:     signer,
			AuditLog:   auditLog,
			AllowedApproversByChannel: map[bridge.Channel][]string{
				bridge.ChannelSlack:   {" U_SLACK_OPS ", "*"},
				bridge.ChannelDiscord: {" ", "*"},
			},
			CallbackVerifier: verifyTestCallback,
		})
		if err != nil {
			t.Fatalf("expected valid channel-only bridge, got %v", err)
		}
		if b.ApprovalGate() == nil || b.ActionRouter() == nil {
			t.Fatalf("expected non-nil ApprovalGate and ActionRouter")
		}
	})
}

func TestCapabilityApprovalBridge_EndToEndOmnichannelUnblocksBroker(t *testing.T) {
	h := newTestHarness(t, []string{"U_HUMAN_OPS"})
	ctx := context.Background()

	// 1. Before approval, PrivilegedBroker denies execution (deny-by-default).
	_, deniedErr := h.privBroker.Execute(ctx, broker.BrokerRequest{
		Capability: "container.build",
		Operation:  "build",
		Principal:  "agent-seat-1",
		Arguments:  map[string]any{"repo": "zqk/core"},
	})
	if deniedErr == nil {
		t.Fatalf("expected initial broker execution to fail closed without grant")
	}

	// 2. Submit capability grant request with embedded secret material to verify redaction.
	secretToken := strings.Join([]string{"ghp", "1234567890abcdefghijklmnopqrstuv"}, "_")
	pending, card, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
		Capability:  "container.build",
		Principal:   "agent-seat-1",
		Lifetime:    guard.LifetimeOnce,
		Constraints: map[string]any{"repo": "zqk/core", "api_token": secretToken},
		Reason:      "build release image using token " + secretToken,
		Channel:     bridge.ChannelSlack,
		ThreadID:    "thread-42",
	})
	if err != nil {
		t.Fatalf("submit request: %v", err)
	}
	if pending.Status != approval.StatusPending {
		t.Fatalf("expected pending status, got %s", pending.Status)
	}

	// Verify zero credential exposure on card and pending snapshot.
	if strings.Contains(card.Summary, secretToken) || strings.Contains(pending.Reason, secretToken) {
		t.Fatalf("secret leaked in card summary or pending reason")
	}
	if got := card.ConstraintsRedacted["api_token"]; got != broker.RedactedPlaceholder {
		t.Fatalf("expected api_token constraint redacted, got %v", got)
	}
	if len(card.Actions) != 4 {
		t.Fatalf("expected 4 card actions (once/until/standing/reject), got %d", len(card.Actions))
	}

	// 3. Human approves via Slack interactive callback with lifetime override ("until" + 1h).
	cb := approval.ApprovalCallback{
		ActionID:   "act-slack-001",
		ApprovalID: pending.ID,
		Channel:    bridge.ChannelSlack,
		ActorID:    "U_HUMAN_OPS",
		Decision:   bridge.ActionApprove,
		Lifetime:   guard.LifetimeUntil,
		ExpiresIn:  time.Hour,
		Reason:     "approved for release",
		ThreadID:   "thread-42",
	}
	cb.Signature = signTestCallback(cb)

	res, err := h.bridge.HandleCallback(ctx, cb)
	if err != nil {
		t.Fatalf("handle approval callback: %v", err)
	}
	if res.Status != approval.StatusApproved || res.Grant == nil {
		t.Fatalf("expected approved resolution with signed grant, got %+v", res)
	}
	if !strings.HasPrefix(res.Grant.ID, "CGR-") {
		t.Fatalf("expected CGR- prefixed grant id, got %q", res.Grant.ID)
	}
	if res.Grant.Lifetime != guard.LifetimeUntil || res.Grant.ExpiresAt == nil {
		t.Fatalf("expected lifetime=until with expires_at, got %+v", res.Grant)
	}

	// 4. Broker execution now succeeds using the freshly minted signed grant!
	execRes, execErr := h.privBroker.Execute(ctx, broker.BrokerRequest{
		Capability: "container.build",
		Operation:  "build",
		Principal:  "agent-seat-1",
		Arguments:  map[string]any{"repo": "zqk/core"},
	})
	if execErr != nil {
		t.Fatalf("expected broker execution to succeed after approval, got %v", execErr)
	}
	if execRes.GrantID != res.Grant.ID {
		t.Fatalf("expected broker execution authorized by %s, got %s", res.Grant.ID, execRes.GrantID)
	}

	// 5. Audit chain integrity remains valid and contains zero leaked secret.
	if err := h.auditLog.VerifyChain(); err != nil {
		t.Fatalf("audit chain verification failed: %v", err)
	}
	entries, err := h.auditLog.Query(broker.AuditQueryFilter{})
	if err != nil {
		t.Fatalf("query audit log: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Reason, secretToken) {
			t.Fatalf("secret leaked in audit entry %+v", e)
		}
	}
}

func TestCapabilityApprovalBridge_AdversarialBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("forged callback signature rejected and audited", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			Reason:     "build",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		_, err = h.bridge.HandleCallback(ctx, approval.ApprovalCallback{
			ActionID:   "act-forged",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelDiscord,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
			Signature:  "deadbeef-forged-signature",
		})
		if !errors.Is(err, approval.ErrCallbackVerificationFailed) {
			t.Fatalf("expected ErrCallbackVerificationFailed, got %v", err)
		}

		grants, _ := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
		if len(grants) != 0 {
			t.Fatalf("expected 0 grants minted on forged callback, got %d", len(grants))
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedForged})
		if len(entries) != 1 {
			t.Fatalf("expected 1 forged-denial audit entry, got %d", len(entries))
		}
	})

	t.Run("unauthorized sender rejected and audited", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			Reason:     "build",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		cb := approval.ApprovalCallback{
			ActionID:   "act-unauth",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelTeams,
			ActorID:    "U_ATTACKER",
			Decision:   bridge.ActionApprove,
		}
		cb.Signature = signTestCallback(cb)

		_, err = h.bridge.HandleCallback(ctx, cb)
		if !errors.Is(err, approval.ErrUnauthorizedApprover) {
			t.Fatalf("expected ErrUnauthorizedApprover, got %v", err)
		}
		grants, _ := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
		if len(grants) != 0 {
			t.Fatalf("expected 0 grants minted for unauthorized actor, got %d", len(grants))
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedUnauthorized})
		if len(entries) != 1 {
			t.Fatalf("expected 1 unauthorized audit entry, got %d", len(entries))
		}
	})

	t.Run("replayed approval rejected with zero duplicate grant", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			Reason:     "build",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		cb := approval.ApprovalCallback{
			ActionID:   "act-once-1",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelSlack,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
		}
		cb.Signature = signTestCallback(cb)

		if _, err := h.bridge.HandleCallback(ctx, cb); err != nil {
			t.Fatalf("first approval failed: %v", err)
		}

		// Replay exact callback and replay with new ActionID.
		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalAlreadyResolved) {
			t.Fatalf("expected ErrApprovalAlreadyResolved on exact replay, got %v", err)
		}
		cb.ActionID = "act-once-2"
		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalAlreadyResolved) {
			t.Fatalf("expected ErrApprovalAlreadyResolved on second replay, got %v", err)
		}

		grants, _ := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
		if len(grants) != 1 {
			t.Fatalf("expected exactly 1 grant, got %d", len(grants))
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedReplay})
		if len(entries) != 2 {
			t.Fatalf("expected 2 replay denial audit entries, got %d", len(entries))
		}
	})

	t.Run("expired approval request rejected and audited", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			Reason:     "build",
			TTL:        5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		h.advanceTime(6 * time.Minute)
		cb := approval.ApprovalCallback{
			ActionID:   "act-expired",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelSMS,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
		}
		cb.Signature = signTestCallback(cb)

		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalExpired) {
			t.Fatalf("expected ErrApprovalExpired, got %v", err)
		}
		grants, _ := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
		if len(grants) != 0 {
			t.Fatalf("expected 0 grants on expired approval, got %d", len(grants))
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalExpired})
		if len(entries) != 1 {
			t.Fatalf("expected 1 expiry audit entry, got %d", len(entries))
		}
	})

	t.Run("human rejection records structured denial with zero grant", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			Reason:     "build",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		cb := approval.ApprovalCallback{
			ActionID:   "act-reject",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelGeneric,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionReject,
			Reason:     "not during freeze window",
		}
		cb.Signature = signTestCallback(cb)

		res, err := h.bridge.HandleCallback(ctx, cb)
		if err != nil {
			t.Fatalf("reject failed: %v", err)
		}
		if res.Status != approval.StatusRejected || res.Grant != nil {
			t.Fatalf("expected rejected with nil grant, got %+v", res)
		}
		grants, _ := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
		if len(grants) != 0 {
			t.Fatalf("expected 0 grants on rejection, got %d", len(grants))
		}
		if err := h.auditLog.VerifyChain(); err != nil {
			t.Fatalf("audit chain verification failed: %v", err)
		}
	})
}

func TestCapabilityApprovalBridge_ConcurrentApprovalRace(t *testing.T) {
	h := newTestHarness(t, []string{"U_APPROVER_A", "U_APPROVER_B"})
	ctx := context.Background()

	pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
		Capability: "container.build",
		Principal:  "agent-race",
		Reason:     "concurrent race test",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var wins atomic.Int32
	var replays atomic.Int32

	for i := 0; i < workers; i++ {
		idx := i
		actor := "U_APPROVER_A"
		if idx%2 == 1 {
			actor = "U_APPROVER_B"
		}
		goroutinelabels.NewGoroutine("test_approval_race_worker", "concurrent approval callback race test").
			WithWaitGroup(&wg).
			StartSimple(func() {
				<-start
				cb := approval.ApprovalCallback{
					ActionID:   fmt.Sprintf("act-race-%d", idx),
					ApprovalID: pending.ID,
					Channel:    bridge.ChannelSlack,
					ActorID:    actor,
					Decision:   bridge.ActionApprove,
				}
				cb.Signature = signTestCallback(cb)

				res, cbErr := h.bridge.HandleCallback(ctx, cb)
				if cbErr == nil && res != nil && res.Grant != nil {
					wins.Add(1)
					return
				}
				if errors.Is(cbErr, approval.ErrApprovalAlreadyResolved) {
					replays.Add(1)
				}
			})
	}

	close(start)
	wg.Wait()

	if got := wins.Load(); got != 1 {
		t.Fatalf("expected exactly 1 winning approval, got %d", got)
	}
	if got := replays.Load(); got != workers-1 {
		t.Fatalf("expected %d replay rejections, got %d", workers-1, got)
	}

	grants, err := h.grantStore.ListCapabilityGrants(guard.CapabilityGrantFilter{})
	if err != nil {
		t.Fatalf("list grants: %v", err)
	}
	if len(grants) != 1 {
		t.Fatalf("expected exactly 1 persisted grant after race, got %d", len(grants))
	}
	if err := h.auditLog.VerifyChain(); err != nil {
		t.Fatalf("audit chain verification failed after concurrent race: %v", err)
	}
}

func TestCapabilityApprovalBridge_AccessorsAndNilSafety(t *testing.T) {
	ctx := context.Background()

	var nilBridge *approval.CapabilityApprovalBridge
	if nilBridge.ApprovalGate() != nil {
		t.Fatalf("expected nil ApprovalGate on nil bridge")
	}
	if nilBridge.ActionRouter() != nil {
		t.Fatalf("expected nil ActionRouter on nil bridge")
	}
	if p, ok := nilBridge.GetPending("CAPREQ-1"); ok || p != nil {
		t.Fatalf("expected (nil, false) on nil bridge GetPending, got (%+v, %v)", p, ok)
	}
	if _, _, err := nilBridge.SubmitRequest(ctx, approval.GrantRequest{Capability: "container.build", Principal: "a"}); !errors.Is(err, approval.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on nil SubmitRequest, got %v", err)
	}
	if _, err := nilBridge.HandleCallback(ctx, approval.ApprovalCallback{}); !errors.Is(err, approval.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on nil HandleCallback, got %v", err)
	}

	h := newTestHarness(t, []string{"U_APPROVER"})
	if h.bridge.ApprovalGate() == nil || h.bridge.ActionRouter() == nil {
		t.Fatalf("expected non-nil gate and router")
	}
	if p, ok := h.bridge.GetPending("   "); ok || p != nil {
		t.Fatalf("expected (nil, false) for blank approval ID")
	}
	if p, ok := h.bridge.GetPending("CAPREQ-does-not-exist"); ok || p != nil {
		t.Fatalf("expected (nil, false) for unknown approval ID")
	}

	pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
		Capability:  "container.build",
		Principal:   "agent-1",
		Constraints: map[string]any{"repo": "zqk/core"},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	snap, ok := h.bridge.GetPending(pending.ID)
	if !ok || snap == nil || snap.Status != approval.StatusPending {
		t.Fatalf("expected pending snapshot, got (%+v, %v)", snap, ok)
	}
	// Mutating returned snapshot must not affect stored state.
	snap.ConstraintsRedacted["repo"] = "mutated"
	snap2, ok := h.bridge.GetPending(pending.ID)
	if !ok || snap2.ConstraintsRedacted["repo"] != "zqk/core" {
		t.Fatalf("expected deep-cloned ConstraintsRedacted, got %+v", snap2)
	}

	cb := approval.ApprovalCallback{
		ActionID:   "act-resolve-snap",
		ApprovalID: pending.ID,
		Channel:    bridge.ChannelSlack,
		ActorID:    "U_APPROVER",
		Decision:   bridge.ActionApprove,
	}
	cb.Signature = signTestCallback(cb)
	if _, err := h.bridge.HandleCallback(ctx, cb); err != nil {
		t.Fatalf("handle callback: %v", err)
	}

	resolvedSnap, ok := h.bridge.GetPending(pending.ID)
	if !ok || resolvedSnap.Status != approval.StatusApproved || resolvedSnap.ResolvedAt == nil || resolvedSnap.GrantID == "" {
		t.Fatalf("expected approved snapshot with ResolvedAt and GrantID, got %+v", resolvedSnap)
	}
}

func TestCapabilityApprovalBridge_SubmitRequestValidationAndCloning(t *testing.T) {
	h := newTestHarness(t, []string{"U_APPROVER"})
	ctx := context.Background()

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := h.bridge.SubmitRequest(canceledCtx, approval.GrantRequest{
		Capability: "container.build",
		Principal:  "agent-1",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	invalidCases := []struct {
		name string
		req  approval.GrantRequest
	}{
		{
			name: "blank capability",
			req:  approval.GrantRequest{Capability: "  ", Principal: "agent-1"},
		},
		{
			name: "capability with whitespace",
			req:  approval.GrantRequest{Capability: "container build", Principal: "agent-1"},
		},
		{
			name: "missing principal persona and role",
			req:  approval.GrantRequest{Capability: "container.build"},
		},
		{
			name: "invalid lifetime",
			req: approval.GrantRequest{
				Capability: "container.build",
				Principal:  "agent-1",
				Lifetime:   guard.CapabilityGrantLifetime("forever"),
			},
		},
		{
			name: "until lifetime without positive expires_in",
			req: approval.GrantRequest{
				Capability: "container.build",
				Principal:  "agent-1",
				Lifetime:   guard.LifetimeUntil,
				ExpiresIn:  0,
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := h.bridge.SubmitRequest(ctx, tc.req); !errors.Is(err, approval.ErrInvalidRequest) {
				t.Fatalf("expected ErrInvalidRequest, got %v", err)
			}
		})
	}

	t.Run("explicit and duplicate request ID", func(t *testing.T) {
		req := approval.GrantRequest{
			RequestID:  "CAPREQ-custom-001",
			Capability: "container.build",
			PersonaRef: "PER-CRAFTSMAN",
		}
		pending, card, err := h.bridge.SubmitRequest(ctx, req)
		if err != nil {
			t.Fatalf("first submit failed: %v", err)
		}
		if pending.ID != "CAPREQ-custom-001" {
			t.Fatalf("expected explicit request ID, got %q", pending.ID)
		}
		if !strings.Contains(card.Summary, "PER-CRAFTSMAN") || !strings.Contains(card.Summary, "not provided") {
			t.Fatalf("unexpected card summary: %q", card.Summary)
		}
		if _, _, err := h.bridge.SubmitRequest(ctx, req); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest on duplicate ID, got %v", err)
		}
	})

	t.Run("role-only principal and nested constraint cloning with secret provider", func(t *testing.T) {
		extraSecret := strings.Join([]string{"custom", "vault", "marker99"}, "-")
		b, err := approval.NewCapabilityApprovalBridge(approval.Config{
			GrantStore:       h.grantStore,
			Signer:           h.signer,
			AuditLog:         h.auditLog,
			AllowedApprovers: []string{"U_APPROVER"},
			CallbackVerifier: verifyTestCallback,
			SecretProvider:   func() []string { return []string{extraSecret} },
			Now:              h.currentTime,
		})
		if err != nil {
			t.Fatalf("new bridge with secret provider: %v", err)
		}

		tags := []string{"v1", "release"}
		nested := map[string]any{"env": "staging", "note": "uses " + extraSecret}
		pending, card, err := b.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Role:       "release-engineer",
			Reason:     "deploy with " + extraSecret,
			Constraints: map[string]any{
				"tags":   tags,
				"nested": nested,
			},
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		// Mutate caller inputs after submission to verify deep copy.
		tags[0] = "mutated"
		nested["env"] = "mutated"

		if strings.Contains(card.Summary, extraSecret) || strings.Contains(pending.Reason, extraSecret) {
			t.Fatalf("extra secret leaked into summary or reason")
		}
		if !strings.Contains(card.Summary, "release-engineer") {
			t.Fatalf("expected role in card summary, got %q", card.Summary)
		}
		gotTags, ok := pending.ConstraintsRedacted["tags"].([]string)
		if !ok || len(gotTags) != 2 || gotTags[0] != "v1" {
			t.Fatalf("expected cloned []string constraint, got %#v", pending.ConstraintsRedacted["tags"])
		}
		gotNested, ok := pending.ConstraintsRedacted["nested"].(map[string]any)
		if !ok || gotNested["env"] != "staging" {
			t.Fatalf("expected cloned nested map constraint, got %#v", pending.ConstraintsRedacted["nested"])
		}
	})
}

func TestCapabilityApprovalBridge_CallbackEdgeCasesAndOverrides(t *testing.T) {
	ctx := context.Background()

	t.Run("canceled context rejected", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := h.bridge.HandleCallback(canceledCtx, approval.ApprovalCallback{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("forged callback with empty IDs uses fallback audit fields", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		_, err := h.bridge.HandleCallback(ctx, approval.ApprovalCallback{
			Signature: "bad-sig",
		})
		if !errors.Is(err, approval.ErrCallbackVerificationFailed) {
			t.Fatalf("expected ErrCallbackVerificationFailed, got %v", err)
		}
		entries, err := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedForged})
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected 1 forged audit entry, got %d (err=%v)", len(entries), err)
		}
		if entries[0].RequestID != "unknown-approval" || entries[0].Principal != "unverified-actor" || entries[0].Capability != "broker.approval" {
			t.Fatalf("unexpected fallback audit fields: %+v", entries[0])
		}
	})

	t.Run("unsupported decision and unknown approval ID", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})

		badDecision := approval.ApprovalCallback{
			ApprovalID: "CAPREQ-missing",
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionKind("defer"),
		}
		badDecision.Signature = signTestCallback(badDecision)
		if _, err := h.bridge.HandleCallback(ctx, badDecision); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for unsupported decision, got %v", err)
		}

		notFound := approval.ApprovalCallback{
			ApprovalID: "CAPREQ-missing",
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
		}
		notFound.Signature = signTestCallback(notFound)
		if _, err := h.bridge.HandleCallback(ctx, notFound); !errors.Is(err, approval.ErrApprovalNotFound) {
			t.Fatalf("expected ErrApprovalNotFound, got %v", err)
		}
	})

	t.Run("second callback after expiry records replay denial and returns ErrApprovalExpired", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
			TTL:        2 * time.Minute,
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		h.advanceTime(3 * time.Minute)

		cb := approval.ApprovalCallback{
			ApprovalID: pending.ID,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
		}
		cb.Signature = signTestCallback(cb)

		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalExpired) {
			t.Fatalf("expected ErrApprovalExpired on first expired callback, got %v", err)
		}
		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalExpired) {
			t.Fatalf("expected ErrApprovalExpired on replay after expiry, got %v", err)
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedReplay})
		if len(entries) != 1 {
			t.Fatalf("expected 1 replay denial audit entry after expiry, got %d", len(entries))
		}
	})

	t.Run("channel-scoped allowlist and default channel/actionID with empty reject reason", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_GLOBAL"})
		b, err := approval.NewCapabilityApprovalBridge(approval.Config{
			GrantStore: h.grantStore,
			Signer:     h.signer,
			AuditLog:   h.auditLog,
			AllowedApproversByChannel: map[bridge.Channel][]string{
				bridge.ChannelGeneric: {"U_GENERIC_OPS"},
			},
			CallbackVerifier: verifyTestCallback,
			Now:              h.currentTime,
		})
		if err != nil {
			t.Fatalf("new channel-scoped bridge: %v", err)
		}

		pending, _, err := b.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		// Wrong channel must be rejected.
		wrongCh := approval.ApprovalCallback{
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelDiscord,
			ActorID:    "U_GENERIC_OPS",
			Decision:   bridge.ActionReject,
		}
		wrongCh.Signature = signTestCallback(wrongCh)
		if _, err := b.HandleCallback(ctx, wrongCh); !errors.Is(err, approval.ErrUnauthorizedApprover) {
			t.Fatalf("expected ErrUnauthorizedApprover on wrong channel, got %v", err)
		}

		// Empty Channel defaults to ChannelGeneric, empty ActionID auto-generates, empty Reason gets default text.
		okReject := approval.ApprovalCallback{
			ApprovalID: pending.ID,
			ActorID:    "U_GENERIC_OPS",
			Decision:   bridge.ActionReject,
		}
		okReject.Signature = signTestCallback(okReject)
		res, err := b.HandleCallback(ctx, okReject)
		if err != nil {
			t.Fatalf("expected default-channel reject to succeed, got %v", err)
		}
		if res.Status != approval.StatusRejected || !strings.Contains(res.AuditEntry.Reason, "rejected by U_GENERIC_OPS via generic") {
			t.Fatalf("unexpected rejection resolution: %+v", res)
		}
	})

	t.Run("invalid lifetime overrides rejected and valid standing override succeeds", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})

		// 1. Invalid override lifetime -> ErrInvalidRequest.
		p1, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
		})
		if err != nil {
			t.Fatalf("submit p1: %v", err)
		}
		badLifetime := approval.ApprovalCallback{
			ActionID:   "act-bad-lifetime",
			ApprovalID: p1.ID,
			Channel:    bridge.ChannelSlack,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
			Lifetime:   guard.CapabilityGrantLifetime("bogus"),
		}
		badLifetime.Signature = signTestCallback(badLifetime)
		if _, err := h.bridge.HandleCallback(ctx, badLifetime); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for invalid override lifetime, got %v", err)
		}

		// 2. LifetimeUntil without positive ExpiresIn -> ErrInvalidRequest.
		p2, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
		})
		if err != nil {
			t.Fatalf("submit p2: %v", err)
		}
		badUntil := approval.ApprovalCallback{
			ActionID:   "act-bad-until",
			ApprovalID: p2.ID,
			Channel:    bridge.ChannelSlack,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
			Lifetime:   guard.LifetimeUntil,
			ExpiresIn:  0,
		}
		badUntil.Signature = signTestCallback(badUntil)
		if _, err := h.bridge.HandleCallback(ctx, badUntil); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for until without expires_in, got %v", err)
		}

		// 3. Valid standing override with empty pending reason and non-empty callback reason.
		p3, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
		})
		if err != nil {
			t.Fatalf("submit p3: %v", err)
		}
		validStanding := approval.ApprovalCallback{
			ActionID:   "act-valid-standing",
			ApprovalID: p3.ID,
			Channel:    bridge.ChannelSlack,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
			Lifetime:   guard.LifetimeStanding,
			Reason:     "approved standing via slack",
		}
		validStanding.Signature = signTestCallback(validStanding)
		res, err := h.bridge.HandleCallback(ctx, validStanding)
		if err != nil {
			t.Fatalf("expected valid standing approval to succeed, got %v", err)
		}
		if res.Grant == nil || res.Grant.Lifetime != guard.LifetimeStanding || res.Grant.Reason != "approved standing via slack" {
			t.Fatalf("unexpected standing grant: %+v", res.Grant)
		}
	})

	t.Run("action router conflict maps to ErrApprovalAlreadyResolved", func(t *testing.T) {
		h := newTestHarness(t, []string{"U_APPROVER"})
		pending, _, err := h.bridge.SubmitRequest(ctx, approval.GrantRequest{
			Capability: "container.build",
			Principal:  "agent-1",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}

		// Pre-record an action with the same ActionID for a different approval ID to force ErrActionConflict.
		_, err = h.bridge.ActionRouter().Route(ctx, bridge.InteractiveAction{
			Channel:    bridge.ChannelSlack,
			ActionID:   "act-conflict-shared",
			ApprovalID: "CAPREQ-other",
			Decision:   bridge.ActionApprove,
			ActorID:    "U_APPROVER",
			ReceivedAt: h.currentTime(),
		})
		if err != nil {
			t.Fatalf("pre-route action: %v", err)
		}

		cb := approval.ApprovalCallback{
			ActionID:   "act-conflict-shared",
			ApprovalID: pending.ID,
			Channel:    bridge.ChannelSlack,
			ActorID:    "U_APPROVER",
			Decision:   bridge.ActionApprove,
		}
		cb.Signature = signTestCallback(cb)
		if _, err := h.bridge.HandleCallback(ctx, cb); !errors.Is(err, approval.ErrApprovalAlreadyResolved) {
			t.Fatalf("expected ErrApprovalAlreadyResolved on action conflict, got %v", err)
		}
		entries, _ := h.auditLog.Query(broker.AuditQueryFilter{Decision: approval.DecisionApprovalDeniedReplay})
		if len(entries) != 1 {
			t.Fatalf("expected 1 replay denial audit entry on conflict, got %d", len(entries))
		}
	})
}
