package agentfeed

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubEventEmitter struct {
	events []any
}

func (s *stubEventEmitter) Emit(ev any) int {
	s.events = append(s.events, ev)
	return 1
}

type boundaryWakeAdapter struct {
	res PeerWakeAdapterResult
	err error
}

func (a boundaryWakeAdapter) Wake(_ context.Context, _ PeerWakeRequest) (PeerWakeAdapterResult, error) {
	return a.res, a.err
}

func writeBoundaryFeedConfig(t *testing.T, root string, enabled bool, mode, feedID string) {
	t.Helper()
	cfg := datacell.AgentChatChannelConfig{
		SchemaVersion:         datacell.AgentChatChannelSchemaVersion,
		Enabled:               enabled,
		DeliveryMode:          mode,
		FeedID:                feedID,
		ContractSchemaVersion: "1",
	}
	if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
		t.Fatalf("write feed config: %v", err)
	}
}

func newBoundaryFeedRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeBoundaryFeedConfig(t, root, true, datacell.DeliveryModeNotify, "AGF-boundary")
	return root
}

func saveAndRestorePeerAckFire(t *testing.T, fn func(PeerAckAwait) error) {
	t.Helper()
	orig := PeerAckAwaitFire
	PeerAckAwaitFire = fn
	t.Cleanup(func() { PeerAckAwaitFire = orig })
}

func saveAndRestoreWakeAdapter(t *testing.T, adapter PeerWakeAdapter) {
	t.Helper()
	orig := CurrentPeerWakeAdapter()
	SetPeerWakeAdapter(adapter)
	t.Cleanup(func() { SetPeerWakeAdapter(orig) })
}

func TestAppendAndPeerAck_FailClosedAndIdempotentBoundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)
	emitter := &stubEventEmitter{}

	if _, err := AppendEvent(AppendEventInput{ProjectRoot: root, Message: "   "}); err == nil {
		t.Fatalf("expected error for blank message")
	}

	disabledRoot := t.TempDir()
	writeBoundaryFeedConfig(t, disabledRoot, false, datacell.DeliveryModeNotify, "AGF-off")
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: disabledRoot, Message: "blocked"}); err == nil {
		t.Fatalf("expected error when feed is disabled")
	}

	offModeRoot := t.TempDir()
	writeBoundaryFeedConfig(t, offModeRoot, true, datacell.DeliveryModeOff, "AGF-mode-off")
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: offModeRoot, Message: "blocked"}); err == nil {
		t.Fatalf("expected error when delivery_mode=off")
	}

	unbondedWT := filepath.Join(t.TempDir(), paths.ProjectDataDir, "worktrees", "wt-unbonded")
	if err := fileutil.EnsureDir(unbondedWT); err != nil {
		t.Fatalf("mkdir unbonded worktree: %v", err)
	}
	if _, err := resolveAppendRoot(unbondedWT); err == nil {
		t.Fatalf("expected unbonded agent worktree to be refused")
	}
	if _, err := resolveTailRoot(""); err == nil {
		t.Fatalf("expected empty tail root error")
	}
	if _, err := resolveTailRoot(unbondedWT); err == nil {
		t.Fatalf("expected unbonded worktree tail root refusal")
	}
	t.Chdir(root)
	if got, err := resolveAppendRoot(""); err != nil || got == "" {
		t.Fatalf("expected cwd fallback for empty append root, got %q err=%v", got, err)
	}

	res, err := AppendEvent(AppendEventInput{
		ProjectRoot:     root,
		Message:         "directed steer",
		AgentID:         "coord-1",
		ToAgentID:       "worker-1",
		EventType:       FeedEventTypeSteering,
		SelfACK:         true,
		NonInterrupting: true,
		InFlightRePrime: true,
		FeedThreadID:    "TH-1",
		Metadata:        map[string]any{"source": "boundary"},
		EventEmitter:    emitter,
	})
	if err != nil || len(emitter.events) != 1 || res.ACK == nil {
		t.Fatalf("expected successful append with emitter and ack, got err=%v events=%d", err, len(emitter.events))
	}

	if _, err := AppendPeerAckWithSession(root, "worker-1", "", "SESS-1", "", "summary"); err == nil {
		t.Fatalf("expected error for empty in_reply_to")
	}
	if _, err := AppendPeerAckWithSession(root, "wrong-seat", "", "SESS-1", res.EventID, "spoof"); !errors.Is(err, ErrPeerAckSeatMismatch) {
		t.Fatalf("expected ErrPeerAckSeatMismatch, got %v", err)
	}
	if _, err := AppendPeerAckWithSession(root, "worker-1", "", "SESS-1", "AFE-missing", "missing"); !errors.Is(err, ErrPeerAckParentNotFound) {
		t.Fatalf("expected ErrPeerAckParentNotFound, got %v", err)
	}

	saveAndRestorePeerAckFire(t, nil)
	firstAck, err := AppendPeerAckWithSession(root, "worker-1", "", "SESS-1", res.EventID, "")
	if err != nil || firstAck.EventID == "" {
		t.Fatalf("first peer ack failed: %+v err=%v", firstAck, err)
	}
	secondAck, err := AppendPeerAckWithSession(root, "worker-1", "", "SESS-1", res.EventID, "duplicate")
	if err != nil || secondAck.EventID != firstAck.EventID {
		t.Fatalf("expected idempotent peer ack event_id %q, got %q err=%v", firstAck.EventID, secondAck.EventID, err)
	}

	if _, err := AppendDeliveryReceipt(root, "coord-1", "", "bad"); err == nil {
		t.Fatalf("expected error for delivery_receipt with empty in_reply_to")
	}
	if dr, err := AppendDeliveryReceipt(root, "coord-1", res.EventID, ""); err != nil || dr.EventID == "" {
		t.Fatalf("expected delivery_receipt default summary success, got %+v err=%v", dr, err)
	}
}

func TestAuthAndPeerAckValidation_FailClosedMatrix(t *testing.T) {
	for _, tc := range []struct {
		name    string
		acct    string
		roles   []string
		wantErr bool
	}{
		{name: "empty account", acct: "", wantErr: true},
		{name: "path traversal", acct: "../admin", wantErr: true},
		{name: "guest literal", acct: "guest", wantErr: true},
		{name: "guest roles only", acct: "user-1", roles: []string{"guest", " "}, wantErr: true},
		{name: "mixed roles allowed", acct: "user-1", roles: []string{"guest", "developer"}, wantErr: false},
		{name: "system account allowed", acct: pkgctx.SystemAccountID, roles: []string{"guest"}, wantErr: false},
	} {
		err := ValidateAuthenticatedFeedCaller(tc.acct, tc.roles)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: wantErr=%v got %v", tc.name, tc.wantErr, err)
		}
	}

	if err := AuthorizeFeedSeat("user-1", []string{"developer"}, nil, ""); err != nil {
		t.Fatalf("empty targetSeat should pass for authenticated caller: %v", err)
	}
	if err := AuthorizeFeedSeat("user-1", []string{"developer"}, nil, "bad/seat"); err == nil {
		t.Fatalf("invalid targetSeat should fail")
	}
	if err := AuthorizeFeedSeat("user-1", []string{"admin"}, nil, "other-seat"); err != nil {
		t.Fatalf("admin role should be privileged: %v", err)
	}
	if err := AuthorizeFeedSeat("user-1", nil, []string{"feed:admin"}, "other-seat"); err != nil {
		t.Fatalf("feed:admin permission should be privileged: %v", err)
	}
	seatAcct := authcred.SeatAccountIDForAgent("worker-9")
	if err := AuthorizeFeedSeat(seatAcct, nil, nil, "worker-9"); err != nil {
		t.Fatalf("canonical seat account should match target seat: %v", err)
	}
	if err := AuthorizeFeedSeat("user-1", nil, nil, "worker-9"); !errors.Is(err, ErrFeedSeatUnauthorized) {
		t.Fatalf("expected ErrFeedSeatUnauthorized, got %v", err)
	}
	if err := AuthorizeFeedTail("user-1", nil, nil, "", ""); !errors.Is(err, ErrFeedSeatUnauthorized) {
		t.Fatalf("unscoped non-privileged tail should fail closed, got %v", err)
	}
	if err := AuthorizeFeedTail("user-1", nil, nil, "user-1", "worker-9"); !errors.Is(err, ErrFeedSeatUnauthorized) {
		t.Fatalf("mismatched toAgentID tail should fail closed, got %v", err)
	}
	if err := AuthorizeFeedTail("user-1", nil, []string{"feed:*"}, "", ""); err != nil {
		t.Fatalf("feed:* permission should allow unscoped tail: %v", err)
	}

	if err := ValidateCallerAgentID("operator"); !errors.Is(err, ErrReservedAgentIdentity) {
		t.Fatalf("expected ErrReservedAgentIdentity for operator, got %v", err)
	}
	if err := ValidateFeedEventID(""); err == nil {
		t.Fatalf("expected error for blank event ID")
	}
	if err := ValidateFeedEventID("AFE ../bad"); err == nil {
		t.Fatalf("expected error for malformed event ID")
	}

	root := newBoundaryFeedRoot(t)
	if err := ValidateExpectedFeedID(root, ""); err != nil {
		t.Fatalf("empty expected feed ID should be no-op: %v", err)
	}
	if err := ValidateExpectedFeedID(root, "AGF-wrong"); err == nil {
		t.Fatalf("mismatched feed ID should error")
	}
	if err := ValidateExpectedFeedID(root, "AGF-boundary"); err != nil {
		t.Fatalf("matching feed ID should succeed: %v", err)
	}
	if _, ok, err := HasExistingPeerAck(root, "", "AFE-1"); err != nil || ok {
		t.Fatalf("empty ackingAgentID should return false, nil")
	}
	if _, ok, err := LookupFeedEvent(root, ""); err != nil || ok {
		t.Fatalf("empty LookupFeedEvent should return false, nil")
	}
	if err := AuthorizePeerAck(root, "", "AFE-1"); err == nil {
		t.Fatalf("empty acking agent should fail AuthorizePeerAck")
	}
	if err := AuthorizePeerAck(root, "worker-1", "bad id"); err == nil {
		t.Fatalf("invalid event ID should fail AuthorizePeerAck")
	}
}

func TestPeerAckAwaitAndDefaultFire_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)
	if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{FromAgentID: "a"}); err == nil {
		t.Fatalf("expected error when event_id is missing")
	}
	if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{EventID: "AFE-1"}); err == nil {
		t.Fatalf("expected error when from_agent_id is missing")
	}
	if _, err := CompletePeerAckAwaits(root, "", "worker-1"); err == nil {
		t.Fatalf("expected error when completing empty event_id")
	}

	if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-await-1",
		FromAgentID: "coord-1",
		ToAgentID:   "worker-1",
	}); err != nil {
		t.Fatalf("register await: %v", err)
	}

	if PeerAckAwaitRelievesOutbox("", "AFE-await-1") {
		t.Fatalf("empty root should not relieve outbox")
	}
	if PeerAckAwaitRelievesOutbox(root, "AFE-await-1") {
		t.Fatalf("open await must not relieve outbox")
	}
	if !PeerAckAwaitRelievesOutbox(root, "AFE-no-row") {
		t.Fatalf("missing await row should relieve outbox")
	}

	// Wrong seat must not complete seat-bound await.
	if done, err := CompletePeerAckAwaits(root, "AFE-await-1", "worker-other"); err != nil || len(done) != 0 {
		t.Fatalf("expected 0 completed awaits for wrong seat, got %d err=%v", len(done), err)
	}

	// Callback error propagation.
	saveAndRestorePeerAckFire(t, func(PeerAckAwait) error { return errors.New("fire boom") })
	if done, err := CompletePeerAckAwaits(root, "AFE-await-1", "worker-1"); err == nil || len(done) != 1 {
		t.Fatalf("expected fire error with 1 completed await, got len=%d err=%v", len(done), err)
	}
	if !PeerAckAwaitRelievesOutbox(root, "AFE-await-1") {
		t.Fatalf("completed await should relieve outbox")
	}

	// Unknown status fails closed (does not relieve outbox).
	unknownPath := peerAckAwaitStorePath(root)
	if err := fileutil.WriteStandardFile(unknownPath, []byte(`{"awaits":[{"id":"A1","event_id":"AFE-unk","status":"mystery","created_at":"bad-ts"}]}`)); err != nil {
		t.Fatalf("write unknown status await: %v", err)
	}
	if PeerAckAwaitRelievesOutbox(root, "AFE-unk") {
		t.Fatalf("unknown await status must fail closed")
	}
	if awaitExpiredEventID("") == "" || awaitExpiredEventID("AW-1") != "AFE-EXPIRED-AW-1" {
		t.Fatalf("unexpected awaitExpiredEventID outputs")
	}

	// defaultPeerAckAwaitFire boundaries: unknown action, missing wake membrane fallback, hard error.
	if err := defaultPeerAckAwaitFire(PeerAckAwait{Action: "custom-noop"}); err != nil {
		t.Fatalf("unknown action should return nil: %v", err)
	}
	saveAndRestoreWakeAdapter(t, boundaryWakeAdapter{err: errors.New("wake membrane missing: none")})
	if err := defaultPeerAckAwaitFire(PeerAckAwait{ProjectRoot: root, EventID: "AFE-fire-1"}); err != nil {
		t.Fatalf("wake_script_missing should fall back to mesh_status append: %v", err)
	}
	saveAndRestoreWakeAdapter(t, boundaryWakeAdapter{err: errors.New("transport broken")})
	if err := defaultPeerAckAwaitFire(PeerAckAwait{ProjectRoot: root, EventID: "AFE-fire-2", FromAgentID: "coord-1"}); err == nil {
		t.Fatalf("expected hard adapter error from defaultPeerAckAwaitFire")
	}
}

func TestDeliverAndUnrepairedWake_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)

	if res := WakePeerOpts(context.Background(), WakePeerOptions{ProjectRoot: root, Message: "  "}); res.Skipped != "empty_message" {
		t.Fatalf("expected empty_message skip, got %+v", res)
	}
	if res := WakePeerOpts(context.Background(), WakePeerOptions{ProjectRoot: "", Message: "hi"}); res.Skipped != "empty_project_root" {
		t.Fatalf("expected empty_project_root skip, got %+v", res)
	}

	// Non-interrupting path appends delivery receipt and records in-flight steering.
	niRes := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot:     root,
		Message:         "in-flight steer",
		ToAgentID:       "worker-1",
		InReplyTo:       "AFE-ni-1",
		NonInterrupting: true,
		InFlightRePrime: true,
	})
	if !niRes.Live || !niRes.NonInterrupting || !niRes.DeliveryReceipt {
		t.Fatalf("expected live non-interrupting result with delivery receipt, got %+v", niRes)
	}

	// Salvage missing shell membrane with MCP live interrupt for coordinator seat.
	if err := SavePeerSeats(root, PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]PeerSeatRecord{
			"coord-mcp": {Wake: WakeMembraneMCP, Duty: SeatKindCoordinator, Conversation: "conv-9"},
		},
	}); err != nil {
		t.Fatalf("save peer seats: %v", err)
	}
	mcpRes := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot:          root,
		Message:              "wake coord",
		ToAgentID:            "coord-mcp",
		InReplyTo:            "AFE-mcp-1",
		DeliveryMode:         datacell.DeliveryModeNotify,
		Adapter:              boundaryWakeAdapter{err: errors.New("wake membrane missing: none")},
		MCPIPCDelivered:      true,
		MCPSubscribersProbed: true,
		MCPSubscriberCount:   1,
	})
	if !mcpRes.Live || mcpRes.Transport != TransportMCPActionRequired || !mcpRes.DeliveryReceipt {
		t.Fatalf("expected MCP salvage with delivery receipt, got %+v", mcpRes)
	}

	// Non-live result with InReplyTo fails closed on delivery_receipt.
	nonLiveRes := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot:  root,
		Message:      "stamp only",
		ToAgentID:    "coord-mcp",
		InReplyTo:    "AFE-stamp-1",
		DeliveryMode: datacell.DeliveryModeNotify,
		Adapter:      boundaryWakeAdapter{res: PeerWakeAdapterResult{Transport: TransportTPMStamp, Live: false}},
	})
	if !strings.Contains(nonLiveRes.Error, "FAIL-CLOSED") {
		t.Fatalf("expected fail-closed delivery receipt error, got %+v", nonLiveRes)
	}

	// Live AgentAPI notify triggers proof-of-life finalize branch.
	liveWorkerRes := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot: root,
		Message:     "notify worker",
		ToAgentID:   "worker-1",
		InReplyTo:   "AFE-w-1",
		Adapter:     boundaryWakeAdapter{res: PeerWakeAdapterResult{Transport: TransportAgentAPINotify, Live: true}},
	})
	if !liveWorkerRes.Live || !liveWorkerRes.DeliveryReceipt {
		t.Fatalf("expected live worker wake with delivery receipt, got %+v", liveWorkerRes)
	}

	// Unrepaired wake classification & notify error swallowing.
	if unrepaired, reason, detail := IsUnrepairedWake(PeerWakeResult{Attempted: false}); unrepaired || reason != "" || detail != "" {
		t.Fatalf("unattempted without skip should not be unrepaired, got %v %v %q", unrepaired, reason, detail)
	}
	if unrepaired, reason, detail := IsUnrepairedWake(PeerWakeResult{Attempted: true, Live: false}); !unrepaired || reason != UnrepairedWakeStampNotLive || detail != "non_live_transport" {
		t.Fatalf("expected stamp_not_live non_live_transport, got %v %v %q", unrepaired, reason, detail)
	}
	desktopNotifyMu.Lock()
	origNotify := desktopNotifyFn
	desktopNotifyFn = func(_, _ string) error { return errors.New("notify err") }
	desktopNotifyMu.Unlock()
	t.Cleanup(func() {
		desktopNotifyMu.Lock()
		desktopNotifyFn = origNotify
		desktopNotifyMu.Unlock()
	})
	if got := AlertUnrepairedWake("AFE-1", "detail", UnrepairedWakeFailed); got != string(UnrepairedWakeFailed) {
		t.Fatalf("unexpected AlertUnrepairedWake result: %q", got)
	}
}

func TestDoctorAndPeerSeatsRefresh_Boundaries(t *testing.T) {
	if formatStaleThreshold(10*time.Minute) != "10m" || formatStaleThreshold(2*time.Hour) != "2h0m0s" {
		t.Fatalf("unexpected formatStaleThreshold outputs")
	}

	inspectPrivilegedWriterSocket("", nil)
	inspectPeerSeatPIDHygiene("", nil)

	root := newBoundaryFeedRoot(t)
	// Trigger vendor path leak detection in lite policy body.
	policyPath := datacell.AgentChatChannelConfigPath(root)
	if err := fileutil.WriteStandardFile(policyPath, []byte("enabled: true\n# .customleak/state\n")); err != nil {
		t.Fatalf("write leaking policy: %v", err)
	}
	docRes := InspectFeed(DoctorOptions{
		ProjectRoot:      root,
		VendorPolicy:     &VendorPathPolicy{ForbiddenMarkers: []string{".customleak"}},
		PruneStaleAwaits: true,
		DryRun:           true,
	})
	if docRes.ContractPathsOK {
		t.Fatalf("expected ContractPathsOK=false on vendor leak")
	}

	// Corrupt peer_seats.json triggers read failure issue.
	seatsPath := paths.PeerSeatsPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(seatsPath)); err != nil {
		t.Fatalf("mkdir peer seats dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(seatsPath, []byte("{corrupt-json")); err != nil {
		t.Fatalf("write corrupt peer_seats: %v", err)
	}
	badSeatRes := DoctorResult{}
	inspectPeerSeatPIDHygiene(root, &badSeatRes)
	if len(badSeatRes.Issues) == 0 {
		t.Fatalf("expected peer_seats_read_failed issue")
	}

	// Valid peer_seats with stale PID + stubbed executable/heartbeat PID collectors.
	if err := SavePeerSeats(root, PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]PeerSeatRecord{
			"seat-a": {PID: 999999999, Wake: WakeMembraneAgentAPI},
			"seat-b": {PID: 0, Wake: WakeMembraneAgentAPI},
		},
	}); err != nil {
		t.Fatalf("save peer seats: %v", err)
	}
	origExecFn := listPeerExecutablePIDsFn
	origAliveFn := listSeatWorkerAlivePIDsFn
	t.Cleanup(func() {
		listPeerExecutablePIDsFn = origExecFn
		listSeatWorkerAlivePIDsFn = origAliveFn
	})

	listPeerExecutablePIDsFn = func() ([]int, error) { return []int{os.Getpid()}, nil }
	listSeatWorkerAlivePIDsFn = func(string) (map[string]int, error) { return map[string]int{"seat-a": os.Getpid()}, nil }

	reconcileRes := DoctorResult{}
	inspectPeerSeatPIDHygiene(root, &reconcileRes)
	if reconcileRes.PeerSeatsLive == 0 || !reconcileRes.PeerWakeLive {
		t.Fatalf("expected reconciled live seat PID, got %+v", reconcileRes)
	}

	if _, err := RefreshPeerSeatsFromLivePIDs("", true); err == nil {
		t.Fatalf("expected error for empty root in RefreshPeerSeatsFromLivePIDs")
	}
	listPeerExecutablePIDsFn = func() ([]int, error) { return nil, errors.New("ps failed") }
	if _, err := RefreshPeerSeatsFromLivePIDs(root, true); err == nil {
		t.Fatalf("expected error when listPeerExecutablePIDsFn fails")
	}
	listPeerExecutablePIDsFn = func() ([]int, error) { return nil, nil }
	listSeatWorkerAlivePIDsFn = func(string) (map[string]int, error) { return nil, errors.New("hb failed") }
	hbErrRes := DoctorResult{}
	inspectPeerSeatPIDHygiene(root, &hbErrRes)
	if len(hbErrRes.Issues) == 0 {
		t.Fatalf("expected heartbeat read failure issue")
	}
}

func prepareBoundaryFeedFile(t *testing.T) (string, string) {
	t.Helper()
	root := newBoundaryFeedRoot(t)
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(feedPath)); err != nil {
		t.Fatalf("mkdir feed dir: %v", err)
	}
	return root, feedPath
}

func TestFollowEvents_EOFPartialOversizeAndLiveLoopBoundaries(t *testing.T) {
	if _, err := (FollowFilter{PollInterval: -time.Second}).Normalize(); err == nil {
		t.Fatalf("expected error for negative poll interval")
	}
	if err := FollowEvents(context.Background(), t.TempDir(), FollowFilter{}, nil); err == nil {
		t.Fatalf("expected error for nil emit callback")
	}

	root, feedPath := prepareBoundaryFeedFile(t)

	// Missing file seekToCurrentEOF succeeds cleanly.
	flMissing := newFeedLineFollower(feedPath)
	if err := flMissing.seekToCurrentEOF(); err != nil {
		t.Fatalf("seekToCurrentEOF on missing file: %v", err)
	}
	closeFeedFileWithLog(nil)

	now := time.Now().UTC().Format(time.RFC3339)
	mkLine := func(id string) string {
		b, err := json.Marshal(map[string]any{
			JSONFieldEventID:          id,
			JSONFieldTimestamp:        now,
			JSONFieldAgentID:          "coord-1",
			JSONFieldMessage:          "msg-" + id,
			objects.FieldKeyEventType: FeedEventTypeSteering,
		})
		if err != nil {
			t.Fatalf("marshal line: %v", err)
		}
		return string(b) + "\n"
	}
	content := mkLine("AFE-1") + mkLine("AFE-2") + mkLine("AFE-3")
	if err := fileutil.WriteStandardFile(feedPath, []byte(content)); err != nil {
		t.Fatalf("write feed lines: %v", err)
	}

	// SkipInitialBacklog exercises seekToCurrentEOF on existing file + OnReady cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	if err := FollowEvents(ctx, root, FollowFilter{
		SkipInitialBacklog: true,
		OnReady:            cancel,
	}, func(TailEvent) error { return nil }); err != nil {
		t.Fatalf("FollowEvents SkipInitialBacklog: %v", err)
	}

	// Ring wraparound (Limit=2 with 3 lines) in runInitialFollowPass.
	var emitted []string
	flRing := newFeedLineFollower(feedPath)
	t.Cleanup(flRing.close)
	normFilter, err := (FollowFilter{Limit: 2}).Normalize()
	if err != nil {
		t.Fatalf("normalize filter: %v", err)
	}
	if err := runInitialFollowPass(context.Background(), flRing, normFilter, nil, time.Now().Add(-time.Hour), func(ev TailEvent) error {
		emitted = append(emitted, ev.EventID)
		return nil
	}); err != nil || len(emitted) != 2 || emitted[0] != "AFE-2" || emitted[1] != "AFE-3" {
		t.Fatalf("expected ring-wrapped [AFE-2 AFE-3], got %v err=%v", emitted, err)
	}
}

func TestFollowEvents_OversizeLiveLoopAndWatchBoundaries(t *testing.T) {
	_, feedPath := prepareBoundaryFeedFile(t)
	now := time.Now().UTC().Format(time.RFC3339)
	lineBytes, err := json.Marshal(map[string]any{
		JSONFieldEventID:          "AFE-live-1",
		JSONFieldTimestamp:        now,
		JSONFieldAgentID:          "coord-1",
		JSONFieldMessage:          "msg-live",
		objects.FieldKeyEventType: FeedEventTypeSteering,
	})
	if err != nil {
		t.Fatalf("marshal line: %v", err)
	}
	if err := fileutil.WriteStandardFile(feedPath, append(lineBytes, '\n')); err != nil {
		t.Fatalf("write feed line: %v", err)
	}
	normFilter, err := (FollowFilter{Limit: 2}).Normalize()
	if err != nil {
		t.Fatalf("normalize filter: %v", err)
	}

	// Oversize line discarding and partial line stitching in consumeChunk / appendPartial.
	flChunk := newFeedLineFollower(feedPath)
	oversize := make([]byte, MaxCorrespondenceLineSize+32)
	for i := range oversize {
		oversize[i] = 'a'
	}
	flChunk.appendPartial(oversize)
	flChunk.appendPartial([]byte("still-discarding"))
	var gotLines []string
	if err := flChunk.consumeChunk([]byte("end-oversize\n{\"ok\":1}\n"), func(line []byte) error {
		gotLines = append(gotLines, string(line))
		return nil
	}); err != nil || len(gotLines) != 1 || gotLines[0] != `{"ok":1}` {
		t.Fatalf("expected oversize discarded and next line kept, got %v err=%v", gotLines, err)
	}

	// Live follow loop closed evCh and errCh exercise disableEvents and disableErrors deterministically.
	closedEv := make(chan fsnotify.Event)
	close(closedEv)
	closedErr := make(chan error)
	close(closedErr)
	w := &feedDirWatcher{targetDir: filepath.Dir(feedPath), evCh: closedEv, errCh: closedErr}
	loopCtx, loopCancel := context.WithCancel(context.Background())
	flLoop := newFeedLineFollower(feedPath)
	t.Cleanup(flLoop.close)
	if err := runLiveFollowLoop(loopCtx, w, flLoop, FollowFilter{PollInterval: time.Hour}, nil, time.Now().Add(-time.Hour), func(TailEvent) error {
		loopCancel()
		return nil
	}); err != nil {
		t.Fatalf("runLiveFollowLoop closed channels: %v", err)
	}
	if w.events() != nil && w.errors() != nil {
		t.Fatalf("expected at least one closed watcher channel to be disabled")
	}
	w.disableEvents()
	w.disableErrors()

	// ensureOpen truncation, replacement, and deletion boundaries.
	flLife := newFeedLineFollower(feedPath)
	t.Cleanup(flLife.close)
	if ready, err := flLife.ensureOpen(); err != nil || !ready {
		t.Fatalf("initial ensureOpen: ready=%v err=%v", ready, err)
	}
	flLife.offset = 999999 // simulate truncation (size < offset)
	if ready, err := flLife.ensureOpen(); err != nil || !ready {
		t.Fatalf("truncated ensureOpen: ready=%v err=%v", ready, err)
	}
	if err := fileutil.Remove(feedPath); err != nil {
		t.Fatalf("remove feed file: %v", err)
	}
	if ready, err := flLife.ensureOpen(); err != nil || ready {
		t.Fatalf("deleted ensureOpen should return false: ready=%v err=%v", ready, err)
	}

	// refreshWatch promotion when target subdirectory appears dynamically.
	dynBase := t.TempDir()
	dynTarget := filepath.Join(dynBase, "nested", "feed.jsonl")
	dynWatcher := newFeedDirWatcher(dynTarget)
	t.Cleanup(dynWatcher.close)
	if err := fileutil.EnsureDir(filepath.Dir(dynTarget)); err != nil {
		t.Fatalf("mkdir dynamic target dir: %v", err)
	}
	dynWatcher.refreshWatch()
	if dynWatcher.watchedDir != filepath.Dir(dynTarget) {
		t.Fatalf("expected watcher to promote to %s, got %s", filepath.Dir(dynTarget), dynWatcher.watchedDir)
	}

	// parseFollowLine edge cases: blank, bad json, suppressed ack, untimed.
	for _, rawLine := range []string{"   ", "{bad", `{"event_type":"kernel_ack","timestamp":"` + now + `"}`, `{"event_type":"steering","timestamp":"not-a-time"}`} {
		if _, ok := parseFollowLine([]byte(rawLine), normFilter, nil, time.Now().Add(-time.Hour), true); ok {
			t.Fatalf("expected parseFollowLine to reject %q", rawLine)
		}
	}
}

func TestSeatWorkerAndOrchestrate_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)
	if err := SavePeerSeats(root, PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]PeerSeatRecord{
			"coord-1":  {Duty: SeatKindCoordinator, Wake: WakeMembraneMCP, PersonaRef: "PER-COORD"},
			"worker-1": {Duty: SeatKindWorker, Wake: WakeMembraneAgentAPI, PersonaRef: "PER-WORKER"},
		},
	}); err != nil {
		t.Fatalf("save peer seats: %v", err)
	}

	if WorkerSeatForPersona(root, "PER-WORKER") != "worker-1" || WorkerSeatForPersona("", "PER-WORKER") != "" {
		t.Fatalf("unexpected WorkerSeatForPersona resolution")
	}
	if !IsCoordinatorDutySeat(root, "coord-1", "") || IsCoordinatorDutySeat(root, "worker-1", "") || IsCoordinatorDutySeat("", "coord-1", "") {
		t.Fatalf("unexpected IsCoordinatorDutySeat classification")
	}
	if _, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{}); err == nil {
		t.Fatalf("expected error for incomplete DispatchOrchestratePlanInput")
	}
	if res, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{ProjectRoot: root, FromAgentID: "a", ToAgentID: "a", PlanID: "PRI-1"}); err != nil || res.Skipped != "same_seat" {
		t.Fatalf("expected same_seat skip, got %+v err=%v", res, err)
	}

	dispRes, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: root,
		FromAgentID: "coord-1",
		ToAgentID:   "worker-1",
		PlanID:      "PRI-247",
		Extra:       "execute now",
	})
	if err != nil || dispRes.EventID == "" {
		t.Fatalf("dispatch orchestrate plan failed: %+v err=%v", dispRes, err)
	}
	if dupRes, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{ProjectRoot: root, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PRI-247"}); err != nil || dupRes.Skipped != "already_awaiting" {
		t.Fatalf("expected already_awaiting skip, got %+v err=%v", dupRes, err)
	}
	for _, msg := range []string{"ATTN worker-1 stale note", "COMMS-CHECK CC-777 ping", "ATTN — COMMS-CHECK invalid-nonce"} {
		if _, err := AppendEvent(AppendEventInput{
			ProjectRoot: root,
			Message:     msg,
			AgentID:     "coord-1",
			ToAgentID:   "worker-1",
			EventType:   FeedEventTypeSteering,
		}); err != nil {
			t.Fatalf("append %q: %v", msg, err)
		}
	}

	saveAndRestorePeerAckFire(t, nil)
	saveAndRestoreWakeAdapter(t, boundaryWakeAdapter{err: errors.New("wake failed")})

	if _, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{}); err == nil {
		t.Fatalf("expected error for empty SeatWorkerOptions")
	}
	swRes, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{
		ProjectRoot: root,
		AgentID:     "worker-1",
		SessionID:   "SESS-W1",
		OnNonComms:  func(_ context.Context, _ CorrespondenceItem, _ string) error { return nil },
	})
	if err != nil || swRes.ProcessedCOMMS != 1 || swRes.Skipped == 0 {
		t.Fatalf("expected 1 processed COMMS + skipped invalid comms, got %+v err=%v", swRes, err)
	}

	if err := handleCommsChallenge(context.Background(), SeatWorkerOptions{ProjectRoot: root, AgentID: "worker-1"}, CommsCheckChallenge{}, 0); err == nil {
		t.Fatalf("expected error for challenge missing event_id")
	}

	// Named ATK handling (error and success paths + sort order) in fresh root.
	atkRoot := newBoundaryFeedRoot(t)
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: atkRoot, Message: "ONLY ATK-1798217136452038000-312c66b6", AgentID: "coord-1", ToAgentID: "worker-2", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append named ATK 1: %v", err)
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: atkRoot, Message: "ONLY ATK-1798217136452038000-312c66b7", AgentID: "coord-1", ToAgentID: "worker-2", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append named ATK 2: %v", err)
	}
	atkErrRes, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{
		ProjectRoot: atkRoot,
		AgentID:     "worker-2",
		OnNamedATK:  func(_ context.Context, _ CorrespondenceItem, _ string) error { return errors.New("atk boom") },
	})
	if err != nil || len(atkErrRes.Errors) == 0 {
		t.Fatalf("expected named ATK handler error recorded, got %+v err=%v", atkErrRes, err)
	}
	atkOKRes, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{
		ProjectRoot: atkRoot,
		AgentID:     "worker-2",
		OnNamedATK:  func(_ context.Context, _ CorrespondenceItem, _ string) error { return nil },
	})
	if err != nil || len(atkOKRes.EventIDs) == 0 {
		t.Fatalf("expected named ATK success recorded, got %+v err=%v", atkOKRes, err)
	}
}

func TestAttemptsPolicyGlobalsCorrespondenceAndRePrime_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)

	if _, err := RecordSeatEventAttempt(root, "worker-1", ""); err == nil {
		t.Fatalf("expected error for empty event_id in attempt ledger")
	}
	if n, err := RecordSeatEventAttempt(root, "worker-1", "AFE-att-1"); err != nil || n != 1 {
		t.Fatalf("expected attempt count 1, got %d err=%v", n, err)
	}
	if got := SeatEventAttemptCount(root, "worker-1", "AFE-att-1"); got != 1 {
		t.Fatalf("expected SeatEventAttemptCount=1, got %d", got)
	}
	if err := ClearSeatEventAttempts(root, "worker-1", "AFE-att-1"); err != nil {
		t.Fatalf("clear attempt: %v", err)
	}
	if err := ClearSeatEventAttempts(root, "worker-1", "AFE-missing"); err != nil {
		t.Fatalf("clear missing attempt should be no-op: %v", err)
	}

	// Correspondence partitioning: unknown type, empty event_id, untargeted wake, broadcast, malformed JSONL.
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(feedPath)); err != nil {
		t.Fatalf("mkdir feed dir: %v", err)
	}
	correspLines := strings.Join([]string{
		"",
		"{bad-json",
		`{"event_id":"E1","event_type":"unknown_custom","agent_id":"a","message":"x"}`,
		`{"event_type":"steering","agent_id":"a","message":"no id"}`,
		`{"event_id":"E2","event_type":"mesh_status","agent_id":"a","message":"broadcast status"}`,
		`{"event_id":"E3","event_type":"wake","agent_id":"a","message":"telemetry wake"}`,
		`{"event_id":"E4","event_type":"steering","agent_id":"a","to_agent_id":"all","message":"broadcast steer"}`,
		`{"event_id":"E5","event_type":"peer_ack","agent_id":"kernel","in_reply_to":"E4","message":"ignored kernel ack"}`,
	}, "\n") + "\n"
	if err := fileutil.WriteStandardFile(feedPath, []byte(correspLines)); err != nil {
		t.Fatalf("write correspondence lines: %v", err)
	}
	snap, err := LoadCorrespondence(root, Seat{AgentID: "worker-1"}, 10)
	if err != nil || len(snap.InboxUnacked) != 1 || snap.InboxUnacked[0].EventID != "E4" {
		t.Fatalf("expected only broadcast E4 in inbox, got %+v err=%v", snap.InboxUnacked, err)
	}

	// TPM ack-theatre and cue boundaries.
	for _, theatre := range []CorrespondenceItem{
		{EventType: FeedEventTypePeerAck},
		{EventType: FeedEventTypeMeshStatus, FromAgentID: "peer-ack-callback", Summary: "PEER_ACK done"},
		{EventType: FeedEventTypeWake, FromAgentID: "scheduler-callback", Message: "tick"},
		{EventType: FeedEventTypeWake, Message: "STAY PARKED"},
	} {
		if !IsAckTheatreInboxItem(theatre) {
			t.Fatalf("expected ack theatre for %+v", theatre)
		}
	}
	if cue := TPMComposerAttnCue(CorrespondenceItem{EventID: "E9", FromAgentID: "w1", Message: "ONLY ATK-1798217136452038000-312c66b6"}, ""); !strings.Contains(cue, "cursor-composer") || !strings.Contains(cue, tpmHourglassCue) {
		t.Fatalf("unexpected TPMComposerAttnCue: %q", cue)
	}

	// RePrime boundaries in isolated root so pending state fallback is exercised cleanly.
	rpRoot := newBoundaryFeedRoot(t)
	if _, err := RePrimeAgentContext(RePrimeInput{}); err == nil {
		t.Fatalf("expected error for missing project_root")
	}
	if _, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: rpRoot}); err == nil {
		t.Fatalf("expected error for missing agent_id")
	}
	if err := RecordInFlightSteering(rpRoot, "reprime-seat", InFlightSteering{EventID: "AFE-rp-1", Message: "steer body"}); err != nil {
		t.Fatalf("record in-flight steering: %v", err)
	}
	rpRes, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: rpRoot, AgentID: "reprime-seat", CurrentContext: "base ctx"})
	if err != nil || !rpRes.Applied || !strings.Contains(rpRes.RePrimedContext, "steer body") {
		t.Fatalf("expected RePrimeAgentContext to apply pending state guidance, got %+v err=%v", rpRes, err)
	}

	// Nil policy/adapter atomic fallbacks and ShellPeerWakeAdapter guards.
	origPol := CurrentVendorPathPolicy()
	vendorPathPolicy.Store(nil)
	if len(CurrentVendorPathPolicy().ForbiddenMarkers) == 0 {
		t.Fatalf("expected default markers when vendorPathPolicy is nil")
	}
	SetVendorPathPolicy(origPol)

	origAdapter := CurrentPeerWakeAdapter()
	peerWakeAdapter.Store(nil)
	if CurrentPeerWakeAdapter() == nil {
		t.Fatalf("expected default shell adapter when peerWakeAdapter is nil")
	}
	SetPeerWakeAdapter(origAdapter)

	var nilShell *ShellPeerWakeAdapter
	if _, err := nilShell.Wake(nilContext, PeerWakeRequest{ProjectRoot: root, SeatKind: SeatKindWorker}); err != nil {
		t.Fatalf("nil ShellPeerWakeAdapter should fall back cleanly: %v", err)
	}
	if _, err := (&ShellPeerWakeAdapter{WorkerScript: "../escape.sh"}).Wake(context.Background(), PeerWakeRequest{ProjectRoot: root, SeatKind: SeatKindWorker}); err == nil {
		t.Fatalf("expected path traversal rejection in ShellPeerWakeAdapter")
	}
}

func TestDoctorExpiryAndSeatWorkerFailure_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)

	// Stalled open await + very old await for InspectFeed auto-expire & stalled reporting.
	oldTime := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339)
	stalledTime := time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339)
	awaitPayload := `{"awaits":[` +
		`{"id":"AW-OLD","event_id":"AFE-OLD","from_agent_id":"coord-1","to_agent_id":"worker-1","status":"open","created_at":"` + oldTime + `"},` +
		`{"id":"AW-STALL","event_id":"AFE-STALL","from_agent_id":"coord-1","to_agent_id":"worker-1","status":"open","created_at":"` + stalledTime + `"}` +
		`]}`
	awaitPath := peerAckAwaitStorePath(root)
	if err := fileutil.EnsureDir(filepath.Dir(awaitPath)); err != nil {
		t.Fatalf("mkdir awaits dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(awaitPath, []byte(awaitPayload)); err != nil {
		t.Fatalf("write awaits: %v", err)
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: root, Message: "seed", AgentID: "coord-1", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("seed feed: %v", err)
	}

	docRes := InspectFeed(DoctorOptions{
		ProjectRoot:         root,
		StaleAwaitThreshold: 5 * time.Minute,
		AutoExpireTTL:       24 * time.Hour,
	})
	if docRes.ExpiredAwaits == nil || docRes.ExpiredAwaits.ExpiredCount != 1 || docRes.FeedHealth != "degraded" {
		t.Fatalf("expected 1 auto-expired and degraded stalled health, got %+v", docRes)
	}
	if expRes, err := ExpireStalePeerAckAwaits(root, 0, false); err != nil || expRes.ExpiredCount != 1 {
		t.Fatalf("expected default-threshold expiry of AW-STALL, got %+v err=%v", expRes, err)
	}
	if expNone, err := ExpirePeerAckAwaits(root, time.Minute); err != nil || len(expNone) != 0 {
		t.Fatalf("expected zero remaining awaits to expire, got %+v err=%v", expNone, err)
	}

	// Blank and corrupt awaits file handling.
	blankRoot := newBoundaryFeedRoot(t)
	blankPath := peerAckAwaitStorePath(blankRoot)
	if err := fileutil.EnsureDir(filepath.Dir(blankPath)); err != nil {
		t.Fatalf("mkdir blank awaits: %v", err)
	}
	if err := fileutil.WriteStandardFile(blankPath, []byte("   \n")); err != nil {
		t.Fatalf("write blank awaits: %v", err)
	}
	if f, err := loadPeerAckAwaitFile(blankRoot); err != nil || len(f.Awaits) != 0 {
		t.Fatalf("expected empty awaits for blank file, got %+v err=%v", f, err)
	}
	if err := fileutil.WriteStandardFile(blankPath, []byte("{bad-json")); err != nil {
		t.Fatalf("write corrupt awaits: %v", err)
	}
	corruptDoc := InspectFeed(DoctorOptions{ProjectRoot: blankRoot, PruneStaleAwaits: true})
	if len(corruptDoc.Issues) == 0 {
		t.Fatalf("expected feed_await_expire_failed issue on corrupt awaits file")
	}

	// defaultPeerAckAwaitFire TestRoot fallback.
	t.Setenv(zqkenv.TestRoot().Name(), root)
	saveAndRestoreWakeAdapter(t, boundaryWakeAdapter{res: PeerWakeAdapterResult{Transport: TransportAgentAPINotify, Live: true}})
	if err := defaultPeerAckAwaitFire(PeerAckAwait{EventID: "AFE-env-root", FromAgentID: "coord-1"}); err != nil {
		t.Fatalf("expected defaultPeerAckAwaitFire TestRoot fallback to succeed: %v", err)
	}

	// inspectPeerSeatPIDHygiene reconcile failure + stale PID + no live PIDs.
	staleRoot := newBoundaryFeedRoot(t)
	if err := SavePeerSeats(staleRoot, PeerSeatsFile{
		SchemaVersion: "1",
		Seats:         map[string]PeerSeatRecord{"dead-seat": {PID: 999999999}},
	}); err != nil {
		t.Fatalf("save stale peer seats: %v", err)
	}
	origExecFn := listPeerExecutablePIDsFn
	listPeerExecutablePIDsFn = func() ([]int, error) { return nil, errors.New("ps boom") }
	t.Cleanup(func() { listPeerExecutablePIDsFn = origExecFn })
	staleDoc := DoctorResult{}
	inspectPeerSeatPIDHygiene(staleRoot, &staleDoc)
	if staleDoc.PeerSeatsLive != 0 || len(staleDoc.Issues) < 2 {
		t.Fatalf("expected reconcile failure + stale pid + no live pids issues, got %+v", staleDoc)
	}
}

func TestSeatWorkerEdgeErrorsFollowAndDispatch_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)
	saveAndRestorePeerAckFire(t, nil)

	// Undirected parent ack authorization & missing-file lookups.
	undir, err := AppendEvent(AppendEventInput{ProjectRoot: root, Message: "open broadcast", AgentID: "coord-1", EventType: FeedEventTypeSteering})
	if err != nil {
		t.Fatalf("append undirected: %v", err)
	}
	if err := AuthorizePeerAck(root, "any-worker", undir.EventID); err != nil {
		t.Fatalf("undirected parent should allow any non-reserved seat: %v", err)
	}
	emptyFeedRoot := newBoundaryFeedRoot(t)
	if _, ok, err := LookupFeedEvent(emptyFeedRoot, "AFE-none"); err != nil || ok {
		t.Fatalf("missing feed file lookup should return false, nil: ok=%v err=%v", ok, err)
	}
	if _, ok, err := HasExistingPeerAck(emptyFeedRoot, "worker-1", "AFE-none"); err != nil || ok {
		t.Fatalf("missing feed file HasExistingPeerAck should return false, nil: ok=%v err=%v", ok, err)
	}

	// COMMS challenge with no FromSeat and no coordinator seat fails cleanly in ProcessSeatInbox.
	noCoordRoot := newBoundaryFeedRoot(t)
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: noCoordRoot, Message: "ATTN w1 — COMMS-CHECK CC-909 — ping", AgentID: "", ToAgentID: "w1", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append stub comms: %v", err)
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: noCoordRoot, Message: "ORCHESTRATE_PLAN PRI-999", AgentID: "coord-x", ToAgentID: "w1", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append orch: %v", err)
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: noCoordRoot, Message: "ATTN w1 leftover", AgentID: "coord-x", ToAgentID: "w1", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append leftover: %v", err)
	}
	noHandlerRes, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{ProjectRoot: noCoordRoot, AgentID: "w1", SkipWake: true})
	if err != nil || noHandlerRes.Skipped < 2 {
		t.Fatalf("expected skipped orch + leftover when OnNonComms is nil, got %+v err=%v", noHandlerRes, err)
	}
	errHandlerRes, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{
		ProjectRoot: noCoordRoot,
		AgentID:     "w1",
		SkipWake:    true,
		OnNonComms:  func(_ context.Context, _ CorrespondenceItem, _ string) error { return errors.New("handler fail") },
	})
	if err != nil || len(errHandlerRes.Errors) == 0 {
		t.Fatalf("expected OnNonComms error recorded, got %+v err=%v", errHandlerRes, err)
	}

	// Cooldown skip in DispatchOrchestratePlan after peer acks initial dispatch.
	disp1, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{ProjectRoot: root, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PRI-COOL"})
	if err != nil || disp1.EventID == "" {
		t.Fatalf("initial dispatch: %+v err=%v", disp1, err)
	}
	if _, err := AppendPeerAckWithSession(root, "worker-1", "", "S1", disp1.EventID, "acked"); err != nil {
		t.Fatalf("ack initial dispatch: %v", err)
	}
	disp2, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{ProjectRoot: root, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PRI-COOL"})
	if err != nil || disp2.Skipped != "cooldown" {
		t.Fatalf("expected cooldown skip, got %+v err=%v", disp2, err)
	}
}

func TestFollowCancelRePrimeAndPersistenceDirErrors_Boundaries(t *testing.T) {
	root := newBoundaryFeedRoot(t)
	saveAndRestorePeerAckFire(t, nil)
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: root, Message: "seed follow", AgentID: "coord-1", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append seed: %v", err)
	}

	// FollowEvents / runInitialFollowPass / drainLines / writeAppendEventAndACK error boundaries.
	if err := FollowEvents(context.Background(), "", FollowFilter{}, func(TailEvent) error { return nil }); err == nil {
		t.Fatalf("expected error for empty root in FollowEvents")
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	feedPath := datacell.AgentChatChannelEventsJSONLPath(root)
	fl := newFeedLineFollower(feedPath)
	t.Cleanup(fl.close)
	if err := runInitialFollowPass(canceledCtx, fl, FollowFilter{Limit: 5}, nil, time.Now().Add(-time.Hour), func(TailEvent) error { return nil }); err != nil {
		t.Fatalf("canceled initial follow pass should return nil: %v", err)
	}
	if err := runInitialFollowPass(context.Background(), fl, FollowFilter{Limit: 5}, nil, time.Now().Add(-time.Hour), func(TailEvent) error { return errors.New("emit stop") }); err == nil {
		t.Fatalf("expected emit error propagation from runInitialFollowPass")
	}
	if err := fl.drainLines(canceledCtx, func([]byte) error { return nil }); err != nil {
		t.Fatalf("canceled drainLines should return nil: %v", err)
	}
	if _, err := writeAppendEventAndACK(t.TempDir(), AppendEventInput{}, map[string]any{}, "m", "E1", time.Now().UTC()); err == nil {
		t.Fatalf("expected open error writing event to directory path")
	}

	// RePrimeAgentContext with AutoAck and empty CurrentContext.
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: root, Message: "live steer for autoack", AgentID: "coord-1", ToAgentID: "auto-seat", EventType: FeedEventTypeSteering}); err != nil {
		t.Fatalf("append live steer: %v", err)
	}
	rpAuto, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: root, AgentID: "auto-seat", AutoAck: true})
	if err != nil || !rpAuto.Applied || len(rpAuto.AckedEventIDs) == 0 {
		t.Fatalf("expected AutoAck RePrimeAgentContext to ack >= 1 event, got %+v err=%v", rpAuto, err)
	}

	// File-as-dir EnsureDir/MkdirAll fail-closed boundaries across persistence helpers.
	blockedRoot := filepath.Join(t.TempDir(), "blocked-root")
	if err := fileutil.WriteStandardFile(blockedRoot, []byte("file")); err != nil {
		t.Fatalf("write blocked root file: %v", err)
	}
	if _, err := WriteSeatWorkerAlive(blockedRoot, "w1", "s1", time.Time{}); err == nil {
		t.Fatalf("expected WriteSeatWorkerAlive EnsureDir error")
	}
	if err := writeSeatEventAttempts(filepath.Join(blockedRoot, "a.json"), map[string]int{"E1": 1}); err == nil {
		t.Fatalf("expected writeSeatEventAttempts EnsureDir error")
	}
	if err := writeOrchestrateDuty(blockedRoot, orchestrateDuty{FromAgentID: "c1"}); err == nil {
		t.Fatalf("expected writeOrchestrateDuty EnsureDir error")
	}
	if err := SavePeerSeats(blockedRoot, PeerSeatsFile{}); err == nil {
		t.Fatalf("expected SavePeerSeats MkdirAll error")
	}
	if err := SaveAgentInFlightState(blockedRoot, AgentInFlightState{AgentID: "w1"}); err == nil {
		t.Fatalf("expected SaveAgentInFlightState EnsureDir error")
	}
	if err := savePeerAckAwaitFile(blockedRoot, peerAckAwaitFile{}); err == nil {
		t.Fatalf("expected savePeerAckAwaitFile EnsureDir error")
	}
}
