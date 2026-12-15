package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const (
	testActorAdmin       = "U_ADMIN_1"
	testActorAdminTwo    = "U_ADMIN_2"
	testActorIntruder    = "U_INTRUDER"
	testActorWildcard    = "*"
	testApprovalOne      = "APR-1001"
	testApprovalTwo      = "APR-1002"
	testApprovalCustom   = "APR-CUSTOM-1"
	testApprovalMissing  = "APR-MISSING"
	testApprovalExpired  = "APR-EXPIRED"
	testApprovalRollback = "APR-ROLLBACK"
	testApprovalRaceSame = "APR-RACE-SAME"
	testApprovalRaceMix  = "APR-RACE-MIX"
	testActionOne        = "act-1001"
	testActionTwo        = "act-1002"
	testActionReplay     = "act-replay-1"
	testActionCustom     = "act-custom-1"
	testTriggerID        = "trig-001"
	testMessageRef       = "msg-001"
	testThreadID         = "thread-001"
	testCacheCapSmall    = 4
	testRaceWorkers      = 24
	testAuditFileCore    = "interactive_actions.go"
	testAuditFileTests   = "interactive_actions_test.go"
	testForgedSigMsg     = "forged webhook signature"
	testResolveFailedMsg = "downstream store unavailable"
	testSeverityHigh     = "high"
	testSeverityMedium   = "medium"
)

type stubActionParser struct {
	action InteractiveAction
	err    error
}

func (p *stubActionParser) ParseAction(_ context.Context, _ map[string]string, _ []byte) (InteractiveAction, error) {
	if p.err != nil {
		return InteractiveAction{}, p.err
	}
	return p.action, nil
}

func TestInteractiveAction_ASTCompliance(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	coreViolations, err := auditor.AuditFile(testAuditFileCore)
	if err != nil {
		t.Fatalf("AuditFile(%q) failed: %v", testAuditFileCore, err)
	}
	for _, v := range coreViolations {
		t.Errorf("[%s] %s:%d: %s (%s)", v.Severity, testAuditFileCore, v.Pos.Line, v.Message, v.Type)
	}

	testViolations, err := auditor.AuditFile(testAuditFileTests)
	if err != nil {
		t.Fatalf("AuditFile(%q) failed: %v", testAuditFileTests, err)
	}
	for _, v := range testViolations {
		if v.Severity == testSeverityHigh || v.Severity == testSeverityMedium {
			t.Errorf("[%s] %s:%d: %s (%s)", v.Severity, testAuditFileTests, v.Pos.Line, v.Message, v.Type)
		}
	}
}

func TestActionRouter_HappyPathApproveRejectAndCustom(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack:   {testActorAdmin},
			ChannelTeams:   {testActorAdmin},
			ChannelDiscord: {testActorAdmin},
		},
	}, DefaultMaxTrackedDecisions)

	var events []ActionEvent
	var eventsMu sync.Mutex

	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		OnResolve: func(_ context.Context, action InteractiveAction) (string, error) {
			return fmt.Sprintf("%s:%s", action.Decision, action.ApprovalID), nil
		},
		EventSink: func(_ context.Context, ev ActionEvent) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		},
		Now: func() time.Time { return fixedNow },
	})

	approveRes, err := router.Route(context.Background(), InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   testActionOne,
		ApprovalID: testApprovalOne,
		Decision:   ActionApprove,
		ActorID:    testActorAdmin,
		TriggerID:  testTriggerID,
		MessageRef: testMessageRef,
		ThreadID:   testThreadID,
		ReceivedAt: fixedNow,
		Metadata:   map[string]string{"source": "button"},
	})
	if err != nil || approveRes.Status != ActionStatusResolved || approveRes.IdempotentReplay {
		t.Fatalf("Route(approve) failed: res=%+v err=%v", approveRes, err)
	}
	if approveRes.Message != "approve:"+testApprovalOne || !approveRes.UpdatedAt.Equal(fixedNow) {
		t.Fatalf("Route(approve) message/timestamp mismatch: %+v", approveRes)
	}

	rec, ok := gate.LookupDecision(testApprovalOne)
	if !ok || rec.Command != CommandApprove || rec.SenderID != testActorAdmin {
		t.Fatalf("ApprovalGate LookupDecision mismatch: ok=%v rec=%+v", ok, rec)
	}

	rejectRes, err := router.Route(context.Background(), InteractiveAction{
		Channel:    ChannelTeams,
		ActionID:   testActionTwo,
		ApprovalID: testApprovalTwo,
		Decision:   ActionReject,
		ActorID:    testActorAdmin,
	})
	if err != nil || rejectRes.Status != ActionStatusResolved || rejectRes.Decision != ActionReject {
		t.Fatalf("Route(reject) failed: res=%+v err=%v", rejectRes, err)
	}

	customRes, err := router.Route(context.Background(), InteractiveAction{
		Channel:    ChannelDiscord,
		ActionID:   testActionCustom,
		ApprovalID: testApprovalCustom,
		Decision:   ActionCustom,
		ActorID:    testActorAdmin,
	})
	if err != nil || customRes.Status != ActionStatusResolved || customRes.Decision != ActionCustom {
		t.Fatalf("Route(custom) failed: res=%+v err=%v", customRes, err)
	}

	eventsMu.Lock()
	eventCount := len(events)
	eventsMu.Unlock()
	if eventCount != 3 {
		t.Fatalf("expected 3 sink events, got %d", eventCount)
	}
}

func TestActionRouter_DefaultMessagesWithoutOnResolve(t *testing.T) {
	t.Parallel()

	router := NewActionRouter(ActionRouterConfig{
		ActorAllowlist: map[Channel][]string{
			ChannelSlack: {testActorAdmin},
		},
	})

	defRes, err := router.Route(context.Background(), InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   "act-default-1",
		ApprovalID: "APR-DEFAULT-1",
		Decision:   ActionApprove,
		ActorID:    testActorAdmin,
	})
	if err != nil || defRes.Status != ActionStatusResolved || defRes.Message == "" {
		t.Fatalf("default router approve failed: res=%+v err=%v", defRes, err)
	}

	defCustom, err := router.Route(context.Background(), InteractiveAction{
		Channel:  ChannelSlack,
		ActionID: "act-default-custom",
		Decision: ActionCustom,
		ActorID:  testActorAdmin,
	})
	if err != nil || defCustom.Status != ActionStatusResolved || defCustom.Message == "" {
		t.Fatalf("default router custom failed: res=%+v err=%v", defCustom, err)
	}
}

func TestActionRouter_IdempotentReplayAndConflict(t *testing.T) {
	t.Parallel()

	var resolveCalls atomic.Int32
	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {testActorAdmin, testActorAdminTwo},
		},
	}, DefaultMaxTrackedDecisions)

	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		OnResolve: func(_ context.Context, _ InteractiveAction) (string, error) {
			resolveCalls.Add(1)
			return "ok", nil
		},
	})

	baseAction := InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   testActionOne,
		ApprovalID: testApprovalOne,
		Decision:   ActionApprove,
		ActorID:    testActorAdmin,
	}

	first, err := router.Route(context.Background(), baseAction)
	if err != nil || first.Status != ActionStatusResolved || first.IdempotentReplay {
		t.Fatalf("first route failed: res=%+v err=%v", first, err)
	}

	// Exact duplicate delivery (same ActionID).
	dupSameID, err := router.Route(context.Background(), baseAction)
	if err != nil || dupSameID.Status != ActionStatusAlreadyResolved || !dupSameID.IdempotentReplay {
		t.Fatalf("expected IdempotentReplay=true, got res=%+v err=%v", dupSameID, err)
	}

	// Duplicate delivery with new ActionID but same ApprovalID + ActorID.
	dupComposite := baseAction
	dupComposite.ActionID = testActionReplay
	dupCompRes, err := router.Route(context.Background(), dupComposite)
	if err != nil || !dupCompRes.IdempotentReplay || dupCompRes.Status != ActionStatusAlreadyResolved {
		t.Fatalf("composite key replay mismatch: res=%+v err=%v", dupCompRes, err)
	}

	// Duplicate same-decision delivery by another authorized actor hits ApprovalGate lookup.
	dupOtherActor := baseAction
	dupOtherActor.ActionID = "act-other-actor-1"
	dupOtherActor.ActorID = testActorAdminTwo
	dupOtherRes, err := router.Route(context.Background(), dupOtherActor)
	if err != nil || !dupOtherRes.IdempotentReplay || dupOtherRes.Status != ActionStatusAlreadyResolved {
		t.Fatalf("other actor gate replay mismatch: res=%+v err=%v", dupOtherRes, err)
	}

	// Conflicting decision via cached key returns ErrActionConflict.
	conflictCached := baseAction
	conflictCached.Decision = ActionReject
	conflictRes, err := router.Route(context.Background(), conflictCached)
	if !errors.Is(err, ErrActionConflict) || conflictRes.Status != ActionStatusRejected || conflictRes.IdempotentReplay {
		t.Fatalf("expected ErrActionConflict on cached conflict, got res=%+v err=%v", conflictRes, err)
	}

	// Conflicting decision by another actor via ApprovalGate returns ErrActionConflict.
	conflictGate := InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   "act-conflict-other-actor",
		ApprovalID: testApprovalOne,
		Decision:   ActionReject,
		ActorID:    testActorAdminTwo,
	}
	conflictGateRes, err := router.Route(context.Background(), conflictGate)
	if !errors.Is(err, ErrActionConflict) || conflictGateRes.Status != ActionStatusRejected {
		t.Fatalf("expected ErrActionConflict on gate conflict, got res=%+v err=%v", conflictGateRes, err)
	}

	if calls := resolveCalls.Load(); calls != 1 {
		t.Fatalf("expected OnResolve called exactly once, got %d", calls)
	}
}

func newTestSlackGate(actors ...string) *ApprovalGate {
	return NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: actors,
		},
	}, DefaultMaxTrackedDecisions)
}

func TestActionRouter_InvalidActionValidationFailClosed(t *testing.T) {
	t.Parallel()

	gate := newTestSlackGate(testActorAdmin)

	router := NewActionRouter(ActionRouterConfig{Gate: gate})

	invalidCases := []struct {
		name   string
		action InteractiveAction
	}{
		{
			name:   "empty channel",
			action: InteractiveAction{ActionID: testActionOne, ApprovalID: testApprovalOne, Decision: ActionApprove, ActorID: testActorAdmin},
		},
		{
			name:   "empty action_id",
			action: InteractiveAction{Channel: ChannelSlack, ApprovalID: testApprovalOne, Decision: ActionApprove, ActorID: testActorAdmin},
		},
		{
			name:   "oversized action_id",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: strings.Repeat("a", MaxActionIDLength+1), ApprovalID: testApprovalOne, Decision: ActionApprove, ActorID: testActorAdmin},
		},
		{
			name:   "unknown decision",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, ApprovalID: testApprovalOne, Decision: ActionKind("nuke"), ActorID: testActorAdmin},
		},
		{
			name:   "missing approval_id on approve",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, Decision: ActionApprove, ActorID: testActorAdmin},
		},
		{
			name:   "oversized approval_id",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, ApprovalID: strings.Repeat("b", MaxApprovalIDLength+1), Decision: ActionApprove, ActorID: testActorAdmin},
		},
		{
			name:   "empty actor_id",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, ApprovalID: testApprovalOne, Decision: ActionApprove},
		},
		{
			name:   "oversized actor_id",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, ApprovalID: testApprovalOne, Decision: ActionApprove, ActorID: strings.Repeat("c", MaxActionActorIDLength+1)},
		},
		{
			name:   "control char in trigger_id",
			action: InteractiveAction{Channel: ChannelSlack, ActionID: testActionOne, ApprovalID: testApprovalOne, Decision: ActionApprove, ActorID: testActorAdmin, TriggerID: "bad\x00trigger"},
		},
	}

	for _, tc := range invalidCases {
		res, err := router.Route(context.Background(), tc.action)
		if !errors.Is(err, ErrInvalidAction) || res.Status != ActionStatusRejected {
			t.Fatalf("%s: expected ErrInvalidAction, got res=%+v err=%v", tc.name, res, err)
		}
	}
	if gate.TrackedCount() != 0 {
		t.Fatalf("expected 0 gate mutations after invalid actions, got %d", gate.TrackedCount())
	}
}

func TestActionRouter_AuthAndApprovalLookupFailClosed(t *testing.T) {
	t.Parallel()

	gate := newTestSlackGate(testActorAdmin, testActorAdminTwo)

	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		ActorAllowlist: map[Channel][]string{
			ChannelSlack: {testActorAdmin},
		},
		ApprovalLookup: func(_ context.Context, approvalID string) error {
			if approvalID == testApprovalMissing {
				return ErrActionApprovalNotFound
			}
			if approvalID == testApprovalExpired {
				return errors.New("expired")
			}
			return nil
		},
	})

	for _, actor := range []string{testActorIntruder, testActorWildcard, testActorAdminTwo} {
		res, err := router.Route(context.Background(), InteractiveAction{
			Channel:    ChannelSlack,
			ActionID:   "act-unauth-" + actor,
			ApprovalID: testApprovalOne,
			Decision:   ActionApprove,
			ActorID:    actor,
		})
		if !errors.Is(err, ErrUnauthorizedActionActor) || res.Status != ActionStatusRejected {
			t.Fatalf("actor %q: expected ErrUnauthorizedActionActor, got res=%+v err=%v", actor, res, err)
		}
	}

	for _, aprID := range []string{testApprovalMissing, testApprovalExpired} {
		res, err := router.Route(context.Background(), InteractiveAction{
			Channel:    ChannelSlack,
			ActionID:   "act-nf-" + aprID,
			ApprovalID: aprID,
			Decision:   ActionApprove,
			ActorID:    testActorAdmin,
		})
		if !errors.Is(err, ErrActionApprovalNotFound) || res.Status != ActionStatusNotFound {
			t.Fatalf("approval %q: expected ErrActionApprovalNotFound, got res=%+v err=%v", aprID, res, err)
		}
	}

	customNF, err := router.Route(context.Background(), InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   "act-custom-nf",
		ApprovalID: testApprovalMissing,
		Decision:   ActionCustom,
		ActorID:    testActorAdmin,
	})
	if !errors.Is(err, ErrActionApprovalNotFound) || customNF.Status != ActionStatusNotFound {
		t.Fatalf("custom not found mismatch: res=%+v err=%v", customNF, err)
	}

	if gate.TrackedCount() != 0 {
		t.Fatalf("expected 0 gate mutations after auth/lookup failures, got %d", gate.TrackedCount())
	}
}

func TestActionRouter_RollbackAndNilSafety(t *testing.T) {
	t.Parallel()

	var failResolve atomic.Bool
	var resolveNotFound atomic.Bool

	gate := newTestSlackGate(testActorAdmin)
	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		OnResolve: func(_ context.Context, _ InteractiveAction) (string, error) {
			if resolveNotFound.Load() {
				return "", ErrActionApprovalNotFound
			}
			if failResolve.Load() {
				return "", errors.New(testResolveFailedMsg)
			}
			return "resolved", nil
		},
	})

	failResolve.Store(true)
	rbAction := InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   "act-rb-1",
		ApprovalID: testApprovalRollback,
		Decision:   ActionApprove,
		ActorID:    testActorAdmin,
	}
	if res, err := router.Route(context.Background(), rbAction); err == nil || res.Status != ActionStatusRejected {
		t.Fatalf("expected OnResolve failure to reject, got res=%+v err=%v", res, err)
	}
	if gate.CheckReplay(testApprovalRollback) {
		t.Fatalf("expected ApprovalGate decision rolled back on OnResolve failure")
	}

	resolveNotFound.Store(true)
	if res, err := router.Route(context.Background(), rbAction); !errors.Is(err, ErrActionApprovalNotFound) || res.Status != ActionStatusNotFound {
		t.Fatalf("expected OnResolve ErrActionApprovalNotFound to return ActionStatusNotFound, got res=%+v err=%v", res, err)
	}
	resolveNotFound.Store(false)
	failResolve.Store(false)

	if res, err := router.Route(context.Background(), rbAction); err != nil || res.Status != ActionStatusResolved {
		t.Fatalf("expected retry after rollback to succeed, got res=%+v err=%v", res, err)
	}

	zeroRouter := NewActionRouter(ActionRouterConfig{})
	if _, err := zeroRouter.Route(context.Background(), rbAction); !errors.Is(err, ErrUnauthorizedActionActor) {
		t.Fatalf("expected zero-config router to fail closed, got %v", err)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := router.Route(cancelledCtx, rbAction); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	var nilRouter *ActionRouter
	if _, err := nilRouter.Route(context.Background(), rbAction); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("nil router Route should return ErrInvalidAction, got %v", err)
	}
	if nilRouter.IdempotencyCacheLen() != 0 {
		t.Fatalf("nil router IdempotencyCacheLen should be 0")
	}
	var nilGate *ApprovalGate
	if _, ok := nilGate.LookupDecision(testApprovalOne); ok || nilGate.hasApprovers() {
		t.Fatalf("nil gate helpers should return false")
	}
}

func TestActionRouter_RouteRawAndParserBoundaries(t *testing.T) {
	t.Parallel()

	gate := NewApprovalGate(CommandAuthPolicy{
		GlobalApprovers: []string{testActorAdmin},
	}, DefaultMaxTrackedDecisions)

	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		Parsers: map[Channel]ActionParser{
			ChannelSlack: &stubActionParser{
				action: InteractiveAction{
					ActionID:   "act-raw-slack-1",
					ApprovalID: "APR-RAW-1",
					Decision:   ActionApprove,
					ActorID:    testActorAdmin,
				},
			},
		},
	})

	if err := router.RegisterParser("", &stubActionParser{}); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for empty channel, got %v", err)
	}
	if err := router.RegisterParser(ChannelTeams, nil); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for nil parser, got %v", err)
	}
	var nilRouter *ActionRouter
	if err := nilRouter.RegisterParser(ChannelTeams, &stubActionParser{}); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for nil router, got %v", err)
	}
	if _, err := nilRouter.RouteRaw(context.Background(), ChannelSlack, nil, []byte("{}")); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for nil router RouteRaw, got %v", err)
	}

	forgedErr := errors.New(testForgedSigMsg)
	if err := router.RegisterParser(ChannelDiscord, &stubActionParser{err: forgedErr}); err != nil {
		t.Fatalf("RegisterParser(discord) failed: %v", err)
	}

	res, err := router.RouteRaw(context.Background(), ChannelSlack, map[string]string{"x-sig": "ok"}, []byte(`{"type":"block_actions"}`))
	if err != nil || res.Status != ActionStatusResolved || res.ApprovalID != "APR-RAW-1" {
		t.Fatalf("RouteRaw(slack) failed: res=%+v err=%v", res, err)
	}

	forgedRes, err := router.RouteRaw(context.Background(), ChannelDiscord, map[string]string{"x-sig": "bad"}, []byte(`{"type":3}`))
	if !errors.Is(err, forgedErr) || forgedRes.Status != ActionStatusRejected {
		t.Fatalf("expected forged signature rejection, got res=%+v err=%v", forgedRes, err)
	}

	if _, err := router.RouteRaw(context.Background(), "", nil, []byte("{}")); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for empty channel, got %v", err)
	}
	if _, err := router.RouteRaw(context.Background(), ChannelSlack, nil, nil); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for empty body, got %v", err)
	}
	oversized := bytes.Repeat([]byte("x"), maxBridgePayloadBytes+1)
	if _, err := router.RouteRaw(context.Background(), ChannelSlack, nil, oversized); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for oversized body, got %v", err)
	}
	if _, err := router.RouteRaw(context.Background(), ChannelTeams, nil, []byte("{}")); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for unregistered channel, got %v", err)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := router.RouteRaw(cancelledCtx, ChannelSlack, nil, []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for RouteRaw, got %v", err)
	}

	if gate.TrackedCount() != 1 {
		t.Fatalf("expected exactly 1 tracked gate decision after RouteRaw failures, got %d", gate.TrackedCount())
	}
}

func TestActionRouter_BoundedIdempotencyCacheEviction(t *testing.T) {
	t.Parallel()

	router := NewActionRouter(ActionRouterConfig{
		ActorAllowlist: map[Channel][]string{
			ChannelSlack: {testActorAdmin},
		},
		IdempotencyCapacity: testCacheCapSmall,
	})

	for i := 1; i <= testCacheCapSmall+3; i++ {
		_, err := router.Route(context.Background(), InteractiveAction{
			Channel:    ChannelSlack,
			ActionID:   fmt.Sprintf("act-evict-%d", i),
			ApprovalID: fmt.Sprintf("APR-EVICT-%d", i),
			Decision:   ActionApprove,
			ActorID:    testActorAdmin,
		})
		if err != nil {
			t.Fatalf("Route(%d) failed: %v", i, err)
		}
	}

	if got := router.IdempotencyCacheLen(); got != testCacheCapSmall {
		t.Fatalf("IdempotencyCacheLen() = %d, want bounded %d", got, testCacheCapSmall)
	}
}

func TestActionRouter_ConcurrentSameDecisionRace(t *testing.T) {
	t.Parallel()

	gate := newTestSlackGate(testActorAdmin)

	var sameWins atomic.Int32
	var sameReplays atomic.Int32
	var resolveCalls atomic.Int32

	router := NewActionRouter(ActionRouterConfig{
		Gate: gate,
		OnResolve: func(_ context.Context, _ InteractiveAction) (string, error) {
			resolveCalls.Add(1)
			return "ok", nil
		},
	})

	var wg sync.WaitGroup
	for i := 0; i < testRaceWorkers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("bridge-action-race-same", "race identical interactive action callbacks").StartSimple(func() {
			defer wg.Done()
			res, err := router.Route(context.Background(), InteractiveAction{
				Channel:    ChannelSlack,
				ActionID:   fmt.Sprintf("act-race-same-%d", idx),
				ApprovalID: testApprovalRaceSame,
				Decision:   ActionApprove,
				ActorID:    testActorAdmin,
			})
			switch {
			case err != nil:
				t.Errorf("worker %d unexpected err: %v", idx, err)
			case res.Status == ActionStatusResolved && !res.IdempotentReplay:
				sameWins.Add(1)
			case res.Status == ActionStatusAlreadyResolved && res.IdempotentReplay:
				sameReplays.Add(1)
			default:
				t.Errorf("worker %d unexpected result: %+v", idx, res)
			}
		})
	}
	wg.Wait()

	if got := sameWins.Load(); got != 1 {
		t.Fatalf("expected exactly 1 winner, got %d", got)
	}
	if got := sameReplays.Load(); got != testRaceWorkers-1 {
		t.Fatalf("expected %d idempotent replays, got %d", testRaceWorkers-1, got)
	}
	if got := resolveCalls.Load(); got != 1 {
		t.Fatalf("expected OnResolve called once, got %d", got)
	}
}

func TestActionRouter_ConcurrentMixedDecisionRace(t *testing.T) {
	t.Parallel()

	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {testActorAdmin, testActorAdminTwo},
		},
	}, DefaultMaxTrackedDecisions)

	router := NewActionRouter(ActionRouterConfig{Gate: gate})

	var mixWins atomic.Int32
	var mixReplays atomic.Int32
	var mixConflicts atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < testRaceWorkers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("bridge-action-race-mix", "race conflicting interactive action callbacks").StartSimple(func() {
			defer wg.Done()
			decision := ActionApprove
			actor := testActorAdmin
			if idx%2 == 1 {
				decision = ActionReject
				actor = testActorAdminTwo
			}
			res, err := router.Route(context.Background(), InteractiveAction{
				Channel:    ChannelSlack,
				ActionID:   fmt.Sprintf("act-race-mix-%d", idx),
				ApprovalID: testApprovalRaceMix,
				Decision:   decision,
				ActorID:    actor,
			})
			switch {
			case errors.Is(err, ErrActionConflict):
				mixConflicts.Add(1)
			case err != nil:
				t.Errorf("mix worker %d unexpected err: %v", idx, err)
			case res.Status == ActionStatusResolved && !res.IdempotentReplay:
				mixWins.Add(1)
			case res.Status == ActionStatusAlreadyResolved && res.IdempotentReplay:
				mixReplays.Add(1)
			default:
				t.Errorf("mix worker %d unexpected res: %+v", idx, res)
			}
		})
	}
	wg.Wait()

	if got := mixWins.Load(); got != 1 {
		t.Fatalf("expected exactly 1 mixed-race winner, got %d", got)
	}
	if got := mixWins.Load() + mixReplays.Load() + mixConflicts.Load(); got != testRaceWorkers {
		t.Fatalf("expected all %d workers accounted for, got %d", testRaceWorkers, got)
	}
}
