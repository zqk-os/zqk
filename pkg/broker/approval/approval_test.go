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
