package approval

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type internalBridgeFixture struct {
	root     string
	store    *guard.CapabilityGrantStore
	signer   *guard.CapabilityGrantSigner
	auditLog *broker.AuditLog
	bridge   *CapabilityApprovalBridge
	now      time.Time
}

func setupInternalBridgeTest(t *testing.T, customSigner *guard.CapabilityGrantSigner) (context.Context, *internalBridgeFixture) {
	t.Helper()
	t.Parallel()
	root := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)

	keyID := guard.Ed25519KeyID(pub)
	signer := customSigner
	if signer == nil {
		signer, err = guard.NewCapabilityGrantSigner(keyID, "operator-approver", priv)
		require.NoError(t, err)
	}

	store, err := guard.NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)

	auditLog, err := broker.NewAuditLog(root)
	require.NoError(t, err)

	now := time.Now().UTC()
	fx := &internalBridgeFixture{
		root:     root,
		store:    store,
		signer:   signer,
		auditLog: auditLog,
		now:      now,
	}

	b, err := NewCapabilityApprovalBridge(Config{
		GrantStore:       store,
		Signer:           signer,
		AuditLog:         auditLog,
		AllowedApprovers: []string{"alice"},
		CallbackVerifier: func(_ context.Context, cb ApprovalCallback) error {
			if strings.TrimSpace(cb.Signature) != "valid-sig" {
				return errors.New("invalid callback signature")
			}
			return nil
		},
		DefaultTTL: 10 * time.Minute,
		Now:        func() time.Time { return fx.now },
	})
	require.NoError(t, err)
	fx.bridge = b
	return context.Background(), fx
}

func submitPendingForTest(t *testing.T, ctx context.Context, b *CapabilityApprovalBridge, reqID, principal, reason string, ttl time.Duration) *PendingApproval {
	t.Helper()
	pending, _, err := b.SubmitRequest(ctx, GrantRequest{
		RequestID:  reqID,
		Capability: "container.build",
		Principal:  principal,
		Reason:     reason,
		TTL:        ttl,
	})
	require.NoError(t, err)
	return pending
}

func breakAuditLogWithDirectory(t *testing.T, auditLog *broker.AuditLog) {
	t.Helper()
	logPath := auditLog.Path()
	if fileutil.Exists(logPath) {
		require.NoError(t, fileutil.Remove(logPath))
	}
	require.NoError(t, fileutil.MkdirAll(logPath, paths.DirPerm750))
}

func TestSubmitRequest_AuditFailureRollsBackPending(t *testing.T) {
	ctx, fx := setupInternalBridgeTest(t, nil)
	breakAuditLogWithDirectory(t, fx.auditLog)

	pending, card, err := fx.bridge.SubmitRequest(ctx, GrantRequest{
		RequestID:  "CAPREQ-ROLLBACK-001",
		Capability: "container.build",
		Principal:  "agent-rollback",
		Reason:     "test audit rollback",
	})
	require.Error(t, err)
	assert.Nil(t, pending)
	assert.Empty(t, card.ApprovalID)

	// Rollback removes pending entry when audit recording fails.
	_, exists := fx.bridge.GetPending("CAPREQ-ROLLBACK-001")
	assert.False(t, exists)
}

func TestHandleCallback_RouteConflictAndGenericRouteError(t *testing.T) {
	ctx, fx := setupInternalBridgeTest(t, nil)
	pending := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-CONFLICT-001", "agent-conflict", "conflict test", 0)

	// Pre-record an approve decision directly on ActionRouter so a subsequent reject triggers ErrActionConflict.
	_, preRouteErr := fx.bridge.router.Route(ctx, bridge.InteractiveAction{
		Channel:    bridge.ChannelGeneric,
		ActionID:   "pre-approve-act",
		ApprovalID: pending.ID,
		Decision:   bridge.ActionApprove,
		ActorID:    "alice",
		ReceivedAt: fx.now,
	})
	require.NoError(t, preRouteErr)

	res, err := fx.bridge.HandleCallback(ctx, ApprovalCallback{
		ActionID:   "conflicting-reject-act",
		ApprovalID: pending.ID,
		Channel:    bridge.ChannelGeneric,
		ActorID:    "alice",
		Decision:   bridge.ActionReject,
		Signature:  "valid-sig",
	})
	require.ErrorIs(t, err, ErrApprovalAlreadyResolved)
	assert.Nil(t, res)

	// Direct routeCallbackAction with cancelled context returns raw routeErr.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, routeErr := fx.bridge.routeCallbackAction(
		cancelledCtx,
		pending.ID,
		ApprovalCallback{ActionID: "cancelled-act", ApprovalID: pending.ID, ActorID: "alice"},
		bridge.ActionApprove,
		bridge.ChannelGeneric,
		"alice",
		pendingAuditMeta{capability: pending.Capability, principal: pending.Principal},
		fx.now,
		nil,
	)
	require.ErrorIs(t, routeErr, context.Canceled)
}

func TestFinalizeDecision_ClaimPendingLockedNegativeBoundaries(t *testing.T) {
	ctx, fx := setupInternalBridgeTest(t, nil)

	// 1. Missing approval ID fails closed with ErrApprovalNotFound.
	_, err := fx.bridge.finalizeDecision(
		"CAPREQ-DOES-NOT-EXIST",
		ApprovalCallback{},
		bridge.ActionReject,
		bridge.ChannelGeneric,
		"alice",
		bridge.ActionResult{},
		fx.now,
		nil,
	)
	require.ErrorIs(t, err, ErrApprovalNotFound)

	// 2. Already-resolved approval fails closed with ErrApprovalAlreadyResolved.
	resolvedReq := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-ALREADY-RESOLVED", "agent-resolved", "already resolved test", 0)
	fx.bridge.mu.Lock()
	fx.bridge.pending[resolvedReq.ID].Status = StatusApproved
	fx.bridge.mu.Unlock()

	_, err = fx.bridge.finalizeDecision(
		resolvedReq.ID,
		ApprovalCallback{},
		bridge.ActionApprove,
		bridge.ChannelGeneric,
		"alice",
		bridge.ActionResult{},
		fx.now,
		nil,
	)
	require.ErrorIs(t, err, ErrApprovalAlreadyResolved)

	// 3. Expired pending approval transitions status to StatusExpired and returns ErrApprovalExpired.
	expReq := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-EXPIRED-CLAIM", "agent-expired", "expired claim test", time.Minute)
	afterExpiry := fx.now.Add(2 * time.Minute)
	_, err = fx.bridge.finalizeDecision(
		expReq.ID,
		ApprovalCallback{},
		bridge.ActionApprove,
		bridge.ChannelGeneric,
		"alice",
		bridge.ActionResult{},
		afterExpiry,
		nil,
	)
	require.ErrorIs(t, err, ErrApprovalExpired)

	snap, ok := fx.bridge.GetPending(expReq.ID)
	require.True(t, ok)
	assert.Equal(t, StatusExpired, snap.Status)
	require.NotNil(t, snap.ResolvedAt)
}

func TestFinalizeApproval_IssueGrantFailureReleasesGateDecision(t *testing.T) {
	// Empty signer passes NewCapabilityApprovalBridge non-nil check but fails IssueCapabilityGrant.
	ctx, fx := setupInternalBridgeTest(t, &guard.CapabilityGrantSigner{})
	pending := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-ISSUE-FAIL", "agent-issue-fail", "signer failure test", 0)

	res, err := fx.bridge.HandleCallback(ctx, ApprovalCallback{
		ActionID:   "act-issue-fail",
		ApprovalID: pending.ID,
		Channel:    bridge.ChannelGeneric,
		ActorID:    "alice",
		Decision:   bridge.ActionApprove,
		Signature:  "valid-sig",
	})
	require.Error(t, err)
	assert.Nil(t, res)

	// Gate decision is released on grant issuance failure so approval is not stuck in gate.
	_, recorded := fx.bridge.ApprovalGate().LookupDecision(pending.ID)
	assert.False(t, recorded)
}

func TestFinalizeRejectionAndApproval_AuditWriteFailuresAndNilHelpers(t *testing.T) {
	ctx, fx := setupInternalBridgeTest(t, nil)
	reqReject := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-REJ-AUDIT-FAIL", "agent-rej-audit", "reject audit fail test", 0)
	reqApprove := submitPendingForTest(t, ctx, fx.bridge, "CAPREQ-APP-AUDIT-FAIL", "agent-app-audit", "approve audit fail test", 0)

	// Replace audit log file with directory so all subsequent audit writes fail deterministically.
	breakAuditLogWithDirectory(t, fx.auditLog)

	// 1. Rejection audit write failure returns error.
	rejRes, rejErr := fx.bridge.HandleCallback(ctx, ApprovalCallback{
		ActionID:   "act-rej-audit-fail",
		ApprovalID: reqReject.ID,
		Channel:    bridge.ChannelGeneric,
		ActorID:    "alice",
		Decision:   bridge.ActionReject,
		Signature:  "valid-sig",
	})
	require.Error(t, rejErr)
	assert.Nil(t, rejRes)

	// 2. Approval audit write failure returns error.
	appRes, appErr := fx.bridge.HandleCallback(ctx, ApprovalCallback{
		ActionID:   "act-app-audit-fail",
		ApprovalID: reqApprove.ID,
		Channel:    bridge.ChannelGeneric,
		ActorID:    "alice",
		Decision:   bridge.ActionApprove,
		Signature:  "valid-sig",
	})
	require.Error(t, appErr)
	assert.Nil(t, appRes)

	// 3. Forged callback while audit log is unwritable exercises recordAuditBestEffort error return.
	_, forgedErr := fx.bridge.HandleCallback(ctx, ApprovalCallback{
		ActionID:   "act-forged-audit-fail",
		ApprovalID: reqApprove.ID,
		Channel:    bridge.ChannelGeneric,
		ActorID:    "mallory",
		Decision:   bridge.ActionApprove,
		Signature:  "bad-sig",
	})
	require.ErrorIs(t, forgedErr, ErrCallbackVerificationFailed)

	// 4. Nil receiver guard on recordAuditBestEffort and nil input guard on clonePendingApproval.
	require.NotPanics(t, func() {
		(*CapabilityApprovalBridge)(nil).recordAuditBestEffort(broker.AuditEntry{RequestID: "nil-bridge"})
	})
	assert.Nil(t, clonePendingApproval(nil))
}
