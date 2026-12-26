package agentfeed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type funcPeerWakeAdapter func(context.Context, PeerWakeRequest) (PeerWakeAdapterResult, error)

func (f funcPeerWakeAdapter) Wake(ctx context.Context, req PeerWakeRequest) (PeerWakeAdapterResult, error) {
	return f(ctx, req)
}

type failingReader struct {
	err error
}

func (f failingReader) Read([]byte) (int, error) {
	return 0, f.err
}

func writeCorruptFeedConfig(t *testing.T, root string) {
	t.Helper()
	cfgPath := datacell.AgentChatChannelConfigPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure config dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte("{not-valid-json")); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
}

func writeEnabledFeedConfig(t *testing.T, root string, enabled bool) string {
	t.Helper()
	cfgPath := datacell.AgentChatChannelConfigPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("ensure config dir: %v", err)
	}
	enabledStr := "true"
	if !enabled {
		enabledStr = "false"
	}
	body := `{"enabled":` + enabledStr + `,"delivery_mode":"notify","feed_id":"test-feed-boundary"}` + "\n"
	if err := fileutil.WriteStandardFile(cfgPath, []byte(body)); err != nil {
		t.Fatalf("write feed config: %v", err)
	}
	return datacell.AgentChatChannelEventsJSONLPath(root)
}

func writeCorruptPeerSeats(t *testing.T, root string) {
	t.Helper()
	p := paths.PeerSeatsPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
		t.Fatalf("ensure peer seats dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(p, []byte("{not-json")); err != nil {
		t.Fatalf("write corrupt peer seats: %v", err)
	}
}

func TestAgentFeedAuthAndPeerSeats_BoundaryPaths(t *testing.T) {
	if err := AuthorizeFeedSeat("", nil, nil, "seat-1"); err == nil {
		t.Fatal("expected unauthenticated error for empty account")
	}
	if !isPrivilegedFeedActor(pkgctx.TestHarnessAccountID, nil, nil) {
		t.Fatal("expected test harness account to be privileged in test mode")
	}

	root := t.TempDir()
	writeCorruptPeerSeats(t, root)
	if _, ok := loadSeatRecord(root, "seat-1"); ok {
		t.Fatal("expected loadSeatRecord false on corrupt peer_seats.json")
	}
	if _, err := ResolvePeerPID(root, "seat-1"); err == nil {
		t.Fatal("expected ResolvePeerPID error on corrupt peer_seats.json")
	}
	if got := WorkerSeatForPersona(root, "PER-TEST"); got != "" {
		t.Fatalf("expected empty WorkerSeatForPersona on corrupt seats, got %q", got)
	}
	if IsCoordinatorDutySeat(root, "seat-1", "") {
		t.Fatal("expected IsCoordinatorDutySeat false on corrupt seats")
	}
}

func TestPeerSeatsRefreshFiles_BoundaryPaths(t *testing.T) {
	root := t.TempDir()
	hbDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "mesh", "seat_workers")
	if err := fileutil.EnsureDir(hbDir); err != nil {
		t.Fatalf("ensure seat_workers dir: %v", err)
	}
	brokenLink := filepath.Join(hbDir, "broken.alive.json")
	if err := fileutil.Symlink(filepath.Join(hbDir, "does-not-exist"), brokenLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	deadJSON := `{"schema":"` + SeatWorkerAliveSchema + `","agent_id":"dead-seat","pid":99999999,"updated_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}`
	if err := fileutil.WriteStandardFile(filepath.Join(hbDir, "dead.alive.json"), []byte(deadJSON)); err != nil {
		t.Fatalf("write dead heartbeat: %v", err)
	}
	alive, err := listSeatWorkerAlivePIDs(root)
	if err != nil || len(alive) != 0 {
		t.Fatalf("expected 0 alive seats, got %v err=%v", alive, err)
	}

	dirRoot := t.TempDir()
	if err := fileutil.EnsureDir(paths.PeerSeatsPath(dirRoot)); err != nil {
		t.Fatalf("mkdir peer_seats.json as dir: %v", err)
	}
	if err := SavePeerSeats(dirRoot, PeerSeatsFile{}); err == nil {
		t.Fatal("expected SavePeerSeats error when target path is a directory")
	}

	corruptRoot := t.TempDir()
	writeCorruptPeerSeats(t, corruptRoot)
	if _, err := loadOrSeedPeerSeats(corruptRoot); err == nil {
		t.Fatal("expected loadOrSeedPeerSeats error on corrupt JSON")
	}
	if _, err := RefreshPeerSeatsFromLivePIDs(corruptRoot, true); err == nil {
		t.Fatal("expected RefreshPeerSeatsFromLivePIDs error on corrupt JSON")
	}
}

func TestPeerSeatsRefreshReconcile_BoundaryPaths(t *testing.T) {
	origHB := listSeatWorkerAlivePIDsFn
	origExec := listPeerExecutablePIDsFn
	origDefaults := DefaultPeerSeatIDs
	t.Cleanup(func() {
		listSeatWorkerAlivePIDsFn = origHB
		listPeerExecutablePIDsFn = origExec
		DefaultPeerSeatIDs = origDefaults
	})

	listSeatWorkerAlivePIDsFn = func(string) (map[string]int, error) {
		return nil, errors.New("heartbeat read boom")
	}
	if _, _, err := collectLivePeerPIDs(t.TempDir()); err == nil {
		t.Fatal("expected collectLivePeerPIDs error")
	}

	selfPID := os.Getpid()
	f := PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]PeerSeatRecord{
			"seat-live": {PID: selfPID},
		},
	}
	res := RefreshPeerSeatsResult{Assigned: map[string]int{}}
	reconcileSeatPIDAssignments(&f, []string{"seat-live"}, []int{selfPID}, map[string]int{}, &res)
	if res.Assigned["seat-live"] != selfPID {
		t.Fatalf("expected preserved live pid %d, got %v", selfPID, res.Assigned)
	}

	emptyRoot := t.TempDir()
	listSeatWorkerAlivePIDsFn = func(string) (map[string]int, error) { return map[string]int{}, nil }
	listPeerExecutablePIDsFn = func() ([]int, error) { return []int{selfPID}, nil }
	DefaultPeerSeatIDs = nil
	refRes, err := RefreshPeerSeatsFromLivePIDs(emptyRoot, true)
	if err != nil {
		t.Fatalf("RefreshPeerSeatsFromLivePIDs: %v", err)
	}
	if !strings.Contains(strings.Join(refRes.Issues, ","), "live_pids_present_but_no_seats_to_assign") {
		t.Fatalf("expected live_pids_present_but_no_seats_to_assign issue, got %v", refRes.Issues)
	}
}

func TestTailEvents_BoundaryPaths(t *testing.T) {
	norm, err := (TailFilter{EventTypes: []string{"chat, ,chat"}}).Normalize()
	if err != nil || len(norm.EventTypes) != 1 || norm.EventTypes[0] != "chat" {
		t.Fatalf("unexpected normalized event types: %v err=%v", norm.EventTypes, err)
	}
	if err := scanBoundedLines(failingReader{err: errors.New("read failed")}, 1024, func([]byte, bool) {}); err == nil {
		t.Fatal("expected scanBoundedLines error")
	}

	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	if _, err := TailEvents(corruptRoot, TailFilter{}); err == nil {
		t.Fatal("expected TailEvents error on corrupt config")
	}

	tailRoot := t.TempDir()
	feedPath := writeEnabledFeedConfig(t, tailRoot, true)
	if err := fileutil.EnsureDir(filepath.Dir(feedPath)); err != nil {
		t.Fatalf("ensure feed dir: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	feedContent := "\n\n{\"event_id\":\"AFE-1\",\"timestamp\":\"" + nowStr + "\",\"event_type\":\"chat\",\"agent_id\":\"a1\",\"message\":\"hi\"}\n"
	if err := fileutil.WriteStandardFile(feedPath, []byte(feedContent)); err != nil {
		t.Fatalf("write feed: %v", err)
	}
	tres, err := TailEvents(tailRoot, TailFilter{})
	if err != nil || len(tres.Events) != 1 {
		t.Fatalf("expected 1 event with blank lines skipped, got %v err=%v", tres.Events, err)
	}

	dirFeedRoot := t.TempDir()
	dirFeedPath := writeEnabledFeedConfig(t, dirFeedRoot, true)
	if err := fileutil.EnsureDir(dirFeedPath); err != nil {
		t.Fatalf("mkdir feed dir: %v", err)
	}
	if _, err := TailEvents(dirFeedRoot, TailFilter{}); err == nil {
		t.Fatal("expected TailEvents error when feed path is directory")
	}
}

func TestFollowEventsIO_BoundaryPaths(t *testing.T) {
	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	var nilCtx context.Context
	if err := FollowEvents(nilCtx, corruptRoot, FollowFilter{}, func(TailEvent) error { return nil }); err == nil {
		t.Fatal("expected FollowEvents error on corrupt config")
	}

	dirFeedRoot := t.TempDir()
	dirFeedPath := writeEnabledFeedConfig(t, dirFeedRoot, true)
	if err := fileutil.EnsureDir(dirFeedPath); err != nil {
		t.Fatalf("mkdir feed dir: %v", err)
	}
	if err := FollowEvents(context.Background(), dirFeedRoot, FollowFilter{}, func(TailEvent) error { return nil }); err == nil {
		t.Fatal("expected FollowEvents error when feed path is directory")
	}

	parentFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteStandardFile(parentFile, []byte("x")); err != nil {
		t.Fatalf("write file: %v", err)
	}
	flBad := newFeedLineFollower(filepath.Join(parentFile, "feed.jsonl"))
	if err := flBad.seekToCurrentEOF(); err == nil {
		t.Fatal("expected seekToCurrentEOF error for ENOTDIR path")
	}
	if _, err := flBad.ensureOpen(); err == nil {
		t.Fatal("expected ensureOpen error for ENOTDIR path")
	}

	tmpFPath := filepath.Join(t.TempDir(), "close-test.txt")
	if err := fileutil.WriteStandardFile(tmpFPath, []byte("ok\n")); err != nil {
		t.Fatalf("write close test file: %v", err)
	}
	f, err := fileutil.Open(tmpFPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = f.Close()
	closeFeedFileWithLog(f)

	watchRoot := t.TempDir()
	deepTarget := filepath.Join(watchRoot, "sub1", "sub2", "events.jsonl")
	w := newFeedDirWatcher(deepTarget)
	defer w.close()
	w.refreshWatch()
	if err := fileutil.EnsureDir(filepath.Dir(deepTarget)); err != nil {
		t.Fatalf("mkdir deep target: %v", err)
	}
	w.watchedDir = filepath.Join(watchRoot, "never-watched")
	w.refreshWatch()
}

func TestFollowEventsCancelAndEmitErr_BoundaryPaths(t *testing.T) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	cancelRoot := t.TempDir()
	cancelFeed := writeEnabledFeedConfig(t, cancelRoot, true)
	if err := fileutil.EnsureDir(filepath.Dir(cancelFeed)); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}
	twoLines := "{\"event_id\":\"AFE-1\",\"timestamp\":\"" + nowStr + "\",\"event_type\":\"chat\",\"agent_id\":\"a1\",\"message\":\"one\"}\n" +
		"{\"event_id\":\"AFE-2\",\"timestamp\":\"" + nowStr + "\",\"event_type\":\"chat\",\"agent_id\":\"a1\",\"message\":\"two\"}\n"
	if err := fileutil.WriteStandardFile(cancelFeed, []byte(twoLines)); err != nil {
		t.Fatalf("write two lines: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	emitted := 0
	if err := FollowEvents(ctx, cancelRoot, FollowFilter{PollInterval: 5 * time.Millisecond}, func(TailEvent) error {
		emitted++
		cancel()
		return nil
	}); err != nil || emitted != 1 {
		t.Fatalf("expected 1 emitted before cancel, got %d err=%v", emitted, err)
	}

	flErr := newFeedLineFollower(cancelFeed)
	defer flErr.close()
	if err := flErr.drainLines(context.Background(), func([]byte) error {
		return errors.New("emit boom")
	}); err == nil {
		t.Fatal("expected drainLines to propagate onLine error")
	}

	liveRoot := t.TempDir()
	liveFeed := writeEnabledFeedConfig(t, liveRoot, true)
	if err := fileutil.EnsureDir(filepath.Dir(liveFeed)); err != nil {
		t.Fatalf("ensure live feed dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(liveFeed, []byte("")); err != nil {
		t.Fatalf("write empty feed: %v", err)
	}
	liveCtx, liveCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer liveCancel()
	liveErr := FollowEvents(liveCtx, liveRoot, FollowFilter{
		SkipInitialBacklog: true,
		PollInterval:       5 * time.Millisecond,
		OnReady: func() {
			_ = fileutil.WriteStandardFile(liveFeed, []byte("{\"event_id\":\"AFE-LIVE\",\"timestamp\":\""+nowStr+"\",\"event_type\":\"chat\",\"agent_id\":\"a1\",\"message\":\"live\"}\n"))
		},
	}, func(TailEvent) error {
		return errors.New("live emit boom")
	})
	if liveErr == nil || !strings.Contains(liveErr.Error(), "live emit boom") {
		t.Fatalf("expected live emit boom error, got %v", liveErr)
	}
}

func TestAwaitPeerAckLockAndExpiry_BoundaryPaths(t *testing.T) {
	blockedRoot := t.TempDir()
	meshAsFile := filepath.Dir(peerAckAwaitStorePath(blockedRoot))
	if err := fileutil.EnsureDir(filepath.Dir(meshAsFile)); err != nil {
		t.Fatalf("ensure parent: %v", err)
	}
	if err := fileutil.WriteStandardFile(meshAsFile, []byte("not-a-dir")); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if _, err := RegisterPeerAckAwait(blockedRoot, PeerAckAwaitInput{EventID: "AFE-BLK-1", FromAgentID: "seat-a"}); err == nil {
		t.Fatal("expected RegisterPeerAckAwait lock error")
	}
	if _, err := CompletePeerAckAwaits(blockedRoot, "AFE-BLK-1", "seat-b"); err == nil {
		t.Fatal("expected CompletePeerAckAwaits lock error")
	}
	if _, err := ListOpenPeerAckAwaits(blockedRoot, "seat-a"); err == nil {
		t.Fatal("expected ListOpenPeerAckAwaits lock error")
	}
	if PeerAckAwaitRelievesOutbox(blockedRoot, "AFE-BLK-1") {
		t.Fatal("expected PeerAckAwaitRelievesOutbox false on lock error")
	}
	if _, err := ExpirePeerAckAwaits(blockedRoot, time.Minute); err == nil {
		t.Fatal("expected ExpirePeerAckAwaits lock error")
	}
	docRes := InspectFeed(DoctorOptions{ProjectRoot: blockedRoot, AutoExpireTTL: time.Minute})
	if !strings.Contains(strings.Join(docRes.Issues, ","), "feed_await_expire_failed") {
		t.Fatalf("expected feed_await_expire_failed issue, got %v", docRes.Issues)
	}

	dirAwaitRoot := t.TempDir()
	if err := fileutil.EnsureDir(peerAckAwaitStorePath(dirAwaitRoot)); err != nil {
		t.Fatalf("mkdir awaits path: %v", err)
	}
	if _, err := loadPeerAckAwaitFile(dirAwaitRoot); err == nil {
		t.Fatal("expected loadPeerAckAwaitFile error when path is directory")
	}

	f := peerAckAwaitFile{Awaits: []PeerAckAwait{{ID: "A1", Status: AwaitStatusOpen, CreatedAt: "not-a-timestamp"}}}
	if exp, changed := expireOpenPeerAckAwaitsLocked(&f, time.Now().UTC(), time.Minute, false); changed || len(exp) != 0 {
		t.Fatalf("expected invalid timestamp skipped, got changed=%v exp=%v", changed, exp)
	}
}

func TestAwaitFireAndAppendErrors_BoundaryPaths(t *testing.T) {
	expRoot := t.TempDir()
	expFeedPath := writeEnabledFeedConfig(t, expRoot, true)
	if err := fileutil.EnsureDir(expFeedPath); err != nil {
		t.Fatalf("mkdir feed path: %v", err)
	}
	oldFile := peerAckAwaitFile{
		Awaits: []PeerAckAwait{{
			ID: "A-OLD", EventID: "AFE-OLD", FromAgentID: "seat-a", ToAgentID: "seat-b",
			Status: AwaitStatusOpen, CreatedAt: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		}},
	}
	if err := savePeerAckAwaitFile(expRoot, oldFile); err != nil {
		t.Fatalf("save old awaits: %v", err)
	}
	if _, err := ExpireStalePeerAckAwaits(expRoot, time.Minute, false); err == nil {
		t.Fatal("expected ExpireStalePeerAckAwaits error when feed append fails")
	}

	t.Setenv("ZQK_TEST_ROOT", "")
	origAdapter := CurrentPeerWakeAdapter()
	SetPeerWakeAdapter(&ShellPeerWakeAdapter{
		WorkerScript: "nonexistent-boundary-worker.sh", CoordinatorScript: "nonexistent-boundary-coord.sh", Fallback: nil,
	})
	t.Cleanup(func() { SetPeerWakeAdapter(origAdapter) })
	if err := defaultPeerAckAwaitFire(PeerAckAwait{EventID: "AFE-CB", FromAgentID: "seat-a", Action: AwaitActionWake, ProjectRoot: expRoot}); err != nil {
		t.Fatalf("expected nil on wake_script_missing fallback, got %v", err)
	}
	SetPeerWakeAdapter(funcPeerWakeAdapter(func(context.Context, PeerWakeRequest) (PeerWakeAdapterResult, error) {
		return PeerWakeAdapterResult{}, errors.New("adapter fail")
	}))
	if err := defaultPeerAckAwaitFire(PeerAckAwait{EventID: "AFE-WD", FromAgentID: "seat-a", Action: AwaitActionWake}); err == nil {
		t.Fatal("expected adapter fail error")
	}

	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: corruptRoot, Message: "hi"}); err == nil {
		t.Fatal("expected AppendEvent error on corrupt config")
	}
	okRoot := t.TempDir()
	writeEnabledFeedConfig(t, okRoot, true)
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: okRoot, Message: "bad meta", Metadata: map[string]any{"bad": make(chan int)}}); err == nil {
		t.Fatal("expected AppendEvent marshal error")
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: expRoot, Message: "dir event path"}); err == nil {
		t.Fatal("expected AppendEvent write error when event path is dir")
	}
}

func TestAppendEnsureDirAndPeerAck_BoundaryPaths(t *testing.T) {
	ensRoot := t.TempDir()
	ensFeedPath := writeEnabledFeedConfig(t, ensRoot, true)
	ensParent := filepath.Dir(ensFeedPath)
	if err := fileutil.EnsureDir(filepath.Dir(ensParent)); err != nil {
		t.Fatalf("ensure grandparent: %v", err)
	}
	if err := fileutil.WriteStandardFile(ensParent, []byte("file-not-dir")); err != nil {
		t.Fatalf("write parent blocker: %v", err)
	}
	if _, err := AppendEvent(AppendEventInput{ProjectRoot: ensRoot, Message: "ensure dir fail"}); err == nil {
		t.Fatal("expected AppendEvent EnsureDir error")
	}

	ackRoot := t.TempDir()
	writeEnabledFeedConfig(t, ackRoot, true)
	parentRes, err := AppendEvent(AppendEventInput{
		ProjectRoot: ackRoot, Message: "parent steer", AgentID: "coord-1", ToAgentID: "worker-1", EventType: FeedEventTypeSteering,
	})
	if err != nil {
		t.Fatalf("append parent: %v", err)
	}
	writeEnabledFeedConfig(t, ackRoot, false)
	if _, err := AppendPeerAckWithSession(ackRoot, "worker-1", "PER-DEV", "sess-1", parentRes.EventID, "ack"); err == nil {
		t.Fatal("expected AppendPeerAckWithSession error when feed disabled")
	}
	writeEnabledFeedConfig(t, ackRoot, true)
	if _, err := RegisterPeerAckAwait(ackRoot, PeerAckAwaitInput{EventID: parentRes.EventID, FromAgentID: "coord-1", ToAgentID: "worker-1"}); err != nil {
		t.Fatalf("register await: %v", err)
	}
	origFire := PeerAckAwaitFire
	PeerAckAwaitFire = func(PeerAckAwait) error { return errors.New("fire boom") }
	t.Cleanup(func() { PeerAckAwaitFire = origFire })
	if _, err := AppendPeerAckWithSession(ackRoot, "worker-1", "PER-DEV", "sess-1", parentRes.EventID, "ack"); err == nil {
		t.Fatal("expected error when await fire fails on fresh peer_ack")
	}
	if _, err := RegisterPeerAckAwait(ackRoot, PeerAckAwaitInput{EventID: parentRes.EventID, FromAgentID: "coord-1", ToAgentID: "worker-1"}); err != nil {
		t.Fatalf("register second await: %v", err)
	}
	idempRes, err := AppendPeerAckWithSession(ackRoot, "worker-1", "PER-DEV", "sess-1", parentRes.EventID, "ack-again")
	if err != nil || idempRes.EventID == "" {
		t.Fatalf("expected idempotent peer_ack success, got %v err=%v", idempRes, err)
	}
}

func TestSeatWorkerAndPeerAckAuth_BoundaryPaths(t *testing.T) {
	aliveDirRoot := t.TempDir()
	if err := fileutil.EnsureDir(SeatWorkerAlivePath(aliveDirRoot, "worker-dir")); err != nil {
		t.Fatalf("mkdir alive path: %v", err)
	}
	if _, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{ProjectRoot: aliveDirRoot, AgentID: "worker-dir"}); err == nil {
		t.Fatal("expected ProcessSeatInbox error when alive path is directory")
	}

	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	if _, err := ProcessSeatInbox(context.Background(), SeatWorkerOptions{ProjectRoot: corruptRoot, AgentID: "worker-corrupt"}); err == nil {
		t.Fatal("expected ProcessSeatInbox error on corrupt config")
	}
	if err := ValidateExpectedFeedID(corruptRoot, "some-id"); err == nil {
		t.Fatal("expected ValidateExpectedFeedID error on corrupt config")
	}
	if _, _, err := HasExistingPeerAck(corruptRoot, "worker-1", "AFE-1"); err == nil {
		t.Fatal("expected HasExistingPeerAck error on corrupt config")
	}
	if err := AuthorizePeerAck(corruptRoot, "kernel", "AFE-1"); err == nil {
		t.Fatal("expected AuthorizePeerAck reserved agent error")
	}
	if err := AuthorizePeerAck(corruptRoot, "worker-1", "AFE-1"); err == nil {
		t.Fatal("expected AuthorizePeerAck config error")
	}
	if _, _, err := LookupFeedEvent(corruptRoot, "AFE-1"); err == nil {
		t.Fatal("expected LookupFeedEvent config error")
	}

	dirFeedRoot := t.TempDir()
	dirFeedPath := writeEnabledFeedConfig(t, dirFeedRoot, true)
	if err := fileutil.EnsureDir(dirFeedPath); err != nil {
		t.Fatalf("mkdir dirFeedPath: %v", err)
	}
	if _, _, err := LookupFeedEvent(dirFeedRoot, "AFE-1"); err == nil {
		t.Fatal("expected LookupFeedEvent read error when feed path is dir")
	}
}

func TestSeatWorkerHandlers_BoundaryPaths(t *testing.T) {
	swRoot := t.TempDir()
	writeEnabledFeedConfig(t, swRoot, true)
	if err := handleCommsChallenge(context.Background(), SeatWorkerOptions{ProjectRoot: swRoot, AgentID: "worker-1"}, CommsCheckChallenge{EventID: "AFE-MISSING", Nonce: "N1"}, 1); err == nil {
		t.Fatal("expected handleCommsChallenge life ack error for missing event")
	}
	commsEv, err := AppendEvent(AppendEventInput{
		ProjectRoot: swRoot, Message: CommsCheckPrefix + " " + CommsNoncePrefix + "42",
		AgentID: "unknown", ToAgentID: "worker-1", EventType: FeedEventTypeSteering,
	})
	if err != nil {
		t.Fatalf("append comms: %v", err)
	}
	if err := handleCommsChallenge(context.Background(), SeatWorkerOptions{ProjectRoot: swRoot, AgentID: "worker-1", SkipWake: true}, CommsCheckChallenge{EventID: commsEv.EventID, Nonce: CommsNoncePrefix + "42"}, 1); err == nil {
		t.Fatal("expected no coordinator seat error")
	}

	var out SeatWorkerResult
	orchHandled := true
	agentXStarted := false
	handleNonCommsItem(context.Background(), SeatWorkerOptions{ProjectRoot: swRoot, AgentID: "worker-1"}, CorrespondenceItem{EventID: "AFE-NONEXISTENT"}, "regular attn", true, &orchHandled, &agentXStarted, &out)
	if len(out.Errors) == 0 {
		t.Fatal("expected supersede ack error when event missing from feed")
	}

	var out2 SeatWorkerResult
	agentXStarted = true
	handleNonCommsItem(context.Background(), SeatWorkerOptions{
		ProjectRoot: swRoot, AgentID: "worker-1", OnNonComms: func(context.Context, CorrespondenceItem, string) error { return nil },
	}, CorrespondenceItem{EventID: "AFE-SKIP"}, "regular attn", false, nil, &agentXStarted, &out2)
	if out2.Skipped != 1 {
		t.Fatalf("expected skipped=1 when agentXStarted already true, got %d", out2.Skipped)
	}

	var out3 SeatWorkerResult
	agentXStarted = false
	handleNonCommsItem(context.Background(), SeatWorkerOptions{
		ProjectRoot: swRoot, AgentID: "worker-1", OnNonComms: func(context.Context, CorrespondenceItem, string) error { return errors.New("non-comms boom") },
	}, CorrespondenceItem{EventID: "AFE-ERR"}, "regular attn", false, nil, &agentXStarted, &out3)
	if len(out3.Errors) != 1 {
		t.Fatalf("expected 1 error from OnNonComms, got %v", out3.Errors)
	}
}

func TestOrchestratePlan_BoundaryPaths(t *testing.T) {
	if got := FirstPersonaRef(map[string]any{objects.FieldKeyPersonaRefs: []any{123}}); got != "" {
		t.Fatalf("expected empty persona ref for non-string slice, got %q", got)
	}
	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	if _, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: corruptRoot, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PLAN-1",
	}); err == nil {
		t.Fatal("expected DispatchOrchestratePlan LoadCorrespondence error")
	}

	orchRoot := t.TempDir()
	writeEnabledFeedConfig(t, orchRoot, true)
	if _, err := AppendEvent(AppendEventInput{
		ProjectRoot: orchRoot, Message: ComposeOrchestratePlanMessage("PLAN-INBOX", ""),
		AgentID: "worker-1", ToAgentID: "coord-1", EventType: FeedEventTypeSteering,
	}); err != nil {
		t.Fatalf("append inbox plan: %v", err)
	}
	if dRes, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: orchRoot, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PLAN-INBOX",
	}); err != nil || dRes.Skipped != "already_inbox" {
		t.Fatalf("expected already_inbox skip, got %+v err=%v", dRes, err)
	}
	writeEnabledFeedConfig(t, orchRoot, false)
	if _, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: orchRoot, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PLAN-DISABLED",
	}); err == nil {
		t.Fatal("expected DispatchOrchestratePlan error when feed disabled")
	}

	orchBlockRoot := t.TempDir()
	writeEnabledFeedConfig(t, orchBlockRoot, true)
	meshBlocker := filepath.Dir(peerAckAwaitStorePath(orchBlockRoot))
	if err := fileutil.EnsureDir(filepath.Dir(meshBlocker)); err != nil {
		t.Fatalf("ensure mesh parent: %v", err)
	}
	if err := fileutil.WriteStandardFile(meshBlocker, []byte("file")); err != nil {
		t.Fatalf("write mesh blocker: %v", err)
	}
	if _, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: orchBlockRoot, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PLAN-AWAIT-ERR",
	}); err == nil {
		t.Fatal("expected DispatchOrchestratePlan register await error")
	}

	orchDutyRoot := t.TempDir()
	writeEnabledFeedConfig(t, orchDutyRoot, true)
	swBlocker := filepath.Dir(orchestrateDutyPath(orchDutyRoot, "coord-1"))
	if err := fileutil.EnsureDir(filepath.Dir(swBlocker)); err != nil {
		t.Fatalf("ensure sw parent: %v", err)
	}
	if err := fileutil.WriteStandardFile(swBlocker, []byte("file")); err != nil {
		t.Fatalf("write sw blocker: %v", err)
	}
	if dutyRes, err := DispatchOrchestratePlan(DispatchOrchestratePlanInput{
		ProjectRoot: orchDutyRoot, FromAgentID: "coord-1", ToAgentID: "worker-1", PlanID: "PLAN-DUTY-ERR",
	}); err != nil || dutyRes.EventID == "" {
		t.Fatalf("expected DispatchOrchestratePlan success with swallowed duty error, got %+v err=%v", dutyRes, err)
	}
}

func TestDeliverReprimeAndShellAdapter_BoundaryPaths(t *testing.T) {
	delivRoot := t.TempDir()
	writeEnabledFeedConfig(t, delivRoot, true)
	if err := SavePeerSeats(delivRoot, PeerSeatsFile{
		SchemaVersion: "1", Seats: map[string]PeerSeatRecord{"worker-pid": {PID: 4242, Conversation: "conv-1"}},
	}); err != nil {
		t.Fatalf("save peer seats: %v", err)
	}
	if gotPID, gotConv := resolveWakeTargetInfo(delivRoot, "worker-pid", 0); gotPID != 4242 || gotConv != "conv-1" {
		t.Fatalf("expected pid=4242 conv=conv-1, got pid=%d conv=%q", gotPID, gotConv)
	}
	if err := fileutil.WriteStandardFile(filepath.Dir(AgentInFlightStatePath(delivRoot, "worker-pid")), []byte("file")); err != nil {
		t.Fatalf("write in_flight blocker: %v", err)
	}
	if niRes := WakePeerOpts(context.Background(), WakePeerOptions{
		ProjectRoot: delivRoot, FromAgentID: "coord-1", ToAgentID: "worker-pid", Message: "keep going", NonInterrupting: true,
	}); !niRes.NonInterrupting || !niRes.Live {
		t.Fatalf("expected non-interrupting live result, got %+v", niRes)
	}
	var nilCtx context.Context
	_ = WakePeerOpts(nilCtx, WakePeerOptions{
		ProjectRoot: delivRoot, FromAgentID: "coord-1", ToAgentID: "worker-pid", Message: "hello",
		Adapter: funcPeerWakeAdapter(func(context.Context, PeerWakeRequest) (PeerWakeAdapterResult, error) {
			return PeerWakeAdapterResult{Transport: TransportAgentAPINotify, Live: true}, nil
		}),
	})
	mcpRes := PeerWakeResult{}
	ApplyMCPLiveInterrupt(&mcpRes, WakeMembraneMCP, datacell.DeliveryModePaste, true, 1, true)
	if mcpRes.Live {
		t.Fatal("expected ApplyMCPLiveInterrupt to ignore non-notify delivery mode")
	}

	shRoot := t.TempDir()
	shAdapter := &ShellPeerWakeAdapter{}
	if p, err := shAdapter.resolveScriptPath(shRoot, SeatKindWorker); err != nil || !strings.HasSuffix(p, shellWakeWorkerScript) {
		t.Fatalf("expected default worker script path, got %q err=%v", p, err)
	}
	if p, err := shAdapter.resolveScriptPath(shRoot, SeatKindCoordinator); err != nil || !strings.HasSuffix(p, shellWakeCoordinatorScript) {
		t.Fatalf("expected default coordinator script path, got %q err=%v", p, err)
	}
	failScript := filepath.Join(paths.ScriptsDirPath(shRoot), "fail-wake.sh")
	if err := fileutil.EnsureDir(filepath.Dir(failScript)); err != nil {
		t.Fatalf("ensure scripts dir: %v", err)
	}
	if err := fileutil.WriteExecutableFile(failScript, []byte("#!/bin/sh\necho failed-script\nexit 1\n")); err != nil {
		t.Fatalf("write failing wake script: %v", err)
	}
	if _, err := (&ShellPeerWakeAdapter{WorkerScript: "fail-wake.sh"}).Wake(context.Background(), PeerWakeRequest{
		ProjectRoot: shRoot, SeatKind: SeatKindWorker, DeliveryMode: datacell.DeliveryModeNotify, PasteText: "hello",
	}); err == nil || !strings.Contains(err.Error(), "failed-script") {
		t.Fatalf("expected failing wake script error, got %v", err)
	}
}

func TestReprime_BoundaryPaths(t *testing.T) {
	corruptRoot := t.TempDir()
	writeCorruptFeedConfig(t, corruptRoot)
	if _, err := ListInFlightSteering(corruptRoot, "worker-1"); err == nil {
		t.Fatal("expected ListInFlightSteering error on corrupt config")
	}
	if _, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: corruptRoot, AgentID: "worker-1"}); err == nil {
		t.Fatal("expected RePrimeAgentContext error on corrupt config")
	}

	repRoot := t.TempDir()
	writeEnabledFeedConfig(t, repRoot, true)
	if _, err := AppendEvent(AppendEventInput{
		ProjectRoot: repRoot, Message: "steer me", AgentID: "coord-1", ToAgentID: "worker-rep", EventType: FeedEventTypeSteering,
	}); err != nil {
		t.Fatalf("append steer: %v", err)
	}
	statePath := AgentInFlightStatePath(repRoot, "worker-rep")
	if err := fileutil.EnsureDir(filepath.Dir(statePath)); err != nil {
		t.Fatalf("ensure state dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(statePath, []byte("{corrupt-state")); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	if repRes, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: repRoot, AgentID: "worker-rep"}); err != nil || !repRes.Applied {
		t.Fatalf("expected RePrimeAgentContext recovery from corrupt state, got %+v err=%v", repRes, err)
	}

	repSaveRoot := t.TempDir()
	writeEnabledFeedConfig(t, repSaveRoot, true)
	if _, err := AppendEvent(AppendEventInput{
		ProjectRoot: repSaveRoot, Message: "steer save fail", AgentID: "coord-1", ToAgentID: "worker-save", EventType: FeedEventTypeSteering,
	}); err != nil {
		t.Fatalf("append steer: %v", err)
	}
	if err := fileutil.EnsureDir(AgentInFlightStatePath(repSaveRoot, "worker-save")); err != nil {
		t.Fatalf("mkdir state path: %v", err)
	}
	if _, err := RePrimeAgentContext(RePrimeInput{ProjectRoot: repSaveRoot, AgentID: "worker-save"}); err == nil {
		t.Fatal("expected RePrimeAgentContext save error when state path is dir")
	}
}
