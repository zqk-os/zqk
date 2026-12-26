package agentfeed

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestRegisterPeerAckAwait_listsOpen(t *testing.T) {
	root := t.TempDir()
	a, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-parent-1",
		FromAgentID: "peer-tpm-01",
		ToAgentID:   "peer-agent-01",
		Action:      AwaitActionWake,
		WakeMessage: "ATTN TPM: peer ack received for AFE-parent-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.Status != AwaitStatusOpen {
		t.Fatalf("await=%+v", a)
	}
	open, err := ListOpenPeerAckAwaits(root, "peer-tpm-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].EventID != "AFE-parent-1" {
		t.Fatalf("open=%+v", open)
	}
	// Other seat sees empty
	other, err := ListOpenPeerAckAwaits(root, "peer-agent-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("other seat should not own await: %+v", other)
	}
}

func TestCompletePeerAckAwaits_firesCallbackOnce(t *testing.T) {
	root := t.TempDir()
	var fires int32
	prev := SetPeerAckAwaitFire(func(a PeerAckAwait) error {
		atomic.AddInt32(&fires, 1)
		if a.EventID != "AFE-parent-2" {
			t.Errorf("event=%s", a.EventID)
		}
		return nil
	})
	t.Cleanup(func() { SetPeerAckAwaitFire(prev) })

	_, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-parent-2",
		FromAgentID: "tpm-seat",
		Action:      AwaitActionWake,
	})
	if err != nil {
		t.Fatal(err)
	}
	done, err := CompletePeerAckAwaits(root, "AFE-parent-2", "agy")
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 1 || done[0].Status != AwaitStatusCompleted {
		t.Fatalf("done=%+v", done)
	}
	if atomic.LoadInt32(&fires) != 1 {
		t.Fatalf("fires=%d", fires)
	}
	// Second complete is no-op
	done2, err := CompletePeerAckAwaits(root, "AFE-parent-2", "agy")
	if err != nil {
		t.Fatal(err)
	}
	if len(done2) != 0 || atomic.LoadInt32(&fires) != 1 {
		t.Fatalf("second complete done=%+v fires=%d", done2, fires)
	}
	open, err := ListOpenPeerAckAwaits(root, "tpm-seat")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
}

func stubPeerAckAwaitFireNoop(t *testing.T) {
	t.Helper()
	prev := SetPeerAckAwaitFire(func(a PeerAckAwait) error { return nil })
	t.Cleanup(func() { SetPeerAckAwaitFire(prev) })
}

func TestAppendPeerAckWithSession_completesOpenAwait(t *testing.T) {
	stubPeerAckAwaitFireNoop(t)

	root := t.TempDir()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        "AGF-ack-closes-await",
	}); err != nil {
		t.Fatal(err)
	}
	steer, err := AppendEvent(AppendEventInput{
		ProjectRoot: root,
		Message:     "ATTN peer-agent-1: COMMS-CHECK",
		AgentID:     "peer-operator-1",
		ToAgentID:   "peer-agent-1",
		Sender:      FeedSenderHumanSteer,
		EventType:   FeedEventTypeSteering,
		SelfACK:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	registeredAwait, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     steer.EventID,
		FromAgentID: "peer-operator-1",
		ToAgentID:   "peer-agent-1",
		Action:      AwaitActionWake,
	})
	if err != nil {
		t.Fatal(err)
	}
	ackRes, err := AppendPeerAckWithSession(root, "peer-agent-1", "PER-ORCH-ALPHA", "ZQK-SESS-1", steer.EventID, "LIFE")
	if err != nil {
		t.Fatal(err)
	}
	if len(ackRes.AwaitsCompleted) != 1 || ackRes.AwaitsCompleted[0].ID != registeredAwait.ID {
		t.Fatalf("expected AwaitsCompleted=[%s], got %+v", registeredAwait.ID, ackRes.AwaitsCompleted)
	}
	repeatRes, err := AppendPeerAckWithSession(root, "peer-agent-1", "PER-ORCH-ALPHA", "ZQK-SESS-1", steer.EventID, "LIFE again")
	if err != nil {
		t.Fatal(err)
	}
	if len(repeatRes.AwaitsCompleted) != 0 {
		t.Fatalf("expected no awaits completed on repeat ack, got %+v", repeatRes.AwaitsCompleted)
	}
	open, err := ListOpenPeerAckAwaits(root, "peer-operator-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("seat-worker peer_ack must close the hourglass await, still open=%+v", open)
	}
}

func TestRegisterPeerAckAwait_requiresEventAndFrom(t *testing.T) {
	root := t.TempDir()
	if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{FromAgentID: "tpm"}); err == nil {
		t.Fatal("expected error for missing event_id")
	}
	if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{EventID: "AFE-x"}); err == nil {
		t.Fatal("expected error for missing from_agent_id")
	}
}

func TestPeerAckAwaitStorePath_underStateMesh(t *testing.T) {
	root := t.TempDir()
	p := peerAckAwaitStorePath(root)
	want := paths.PeerAckAwaitsPath(root)
	if p != want {
		t.Fatalf("path=%q want %q", p, want)
	}
}

func TestPeerAckAwaitRelievesOutbox_terminal(t *testing.T) {
	root := t.TempDir()
	a, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-live",
		FromAgentID: "tpm-seat",
		Action:      AwaitActionWake,
	})
	if err != nil {
		t.Fatal(err)
	}
	if PeerAckAwaitRelievesOutbox(root, a.EventID) {
		t.Fatal("open await must not relieve outbox")
	}
	if _, err := ExpirePeerAckAwaits(root, 0); err != nil {
		t.Fatal(err)
	}
	if !PeerAckAwaitRelievesOutbox(root, a.EventID) {
		t.Fatal("expired await should relieve outbox")
	}
}

func TestPeerAckAwaitRelievesOutbox_missingAwaitRelieves(t *testing.T) {
	root := t.TempDir()
	if !PeerAckAwaitRelievesOutbox(root, "AFE-never-registered") {
		t.Fatal("missing await record must relieve outbox (stale JSONL steers)")
	}
}

func TestPeerAckAwaitRelievesOutbox_completedRelieves(t *testing.T) {
	stubPeerAckAwaitFireNoop(t)
	root := t.TempDir()
	a, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-done",
		FromAgentID: "tpm-seat",
		ToAgentID:   "agy-seat",
		Action:      AwaitActionWake,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompletePeerAckAwaits(root, a.EventID, "agy-seat"); err != nil {
		t.Fatal(err)
	}
	if !PeerAckAwaitRelievesOutbox(root, a.EventID) {
		t.Fatal("completed await should relieve outbox")
	}
}

func TestExpirePeerAckAwaits(t *testing.T) {
	root := t.TempDir()

	// Register an await
	a, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
		EventID:     "AFE-stale",
		FromAgentID: "tpm-seat",
		Action:      AwaitActionWake,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Advance monotonic clock past registration timestamp deterministically.
	mark := time.Now()
	for !time.Now().After(mark) {
		runtime.Gosched()
	}

	// Expire with a very long timeout (should not expire)
	expired, err := ExpirePeerAckAwaits(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 0 {
		t.Fatalf("expected 0 expired, got %d", len(expired))
	}

	// Expire with a 0 timeout (should expire it immediately)
	expired, err = ExpirePeerAckAwaits(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 {
		t.Fatalf("expected 1 expired, got %d", len(expired))
	}
	if expired[0].ID != a.ID || expired[0].Status != AwaitStatusExpired {
		t.Fatalf("unexpected expired await: %+v", expired[0])
	}

	// List open awaits should now be empty
	open, err := ListOpenPeerAckAwaits(root, "tpm-seat")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("expected 0 open awaits, got %d", len(open))
	}
}

func TestCompletePeerAckAwaits_ConcurrentHookSwapRaceClean(t *testing.T) {
	root := t.TempDir()
	var firedCount atomic.Int64
	prev := SetPeerAckAwaitFire(func(PeerAckAwait) error {
		firedCount.Add(1)
		return nil
	})
	t.Cleanup(func() { SetPeerAckAwaitFire(prev) })

	const totalAwaits = 16
	eventIDs := make([]string, totalAwaits)
	for i := range totalAwaits {
		eventIDs[i] = fmt.Sprintf("AFE-race-%d", i)
		if _, err := RegisterPeerAckAwait(root, PeerAckAwaitInput{
			EventID:     eventIDs[i],
			FromAgentID: "coord-race",
			ToAgentID:   "worker-race",
			Action:      AwaitActionWake,
		}); err != nil {
			t.Fatalf("RegisterPeerAckAwait(%d): %v", i, err)
		}
	}

	var wg sync.WaitGroup
	errCh := make(chan error, totalAwaits*2)

	goroutinelabels.NewGoroutine("agentfeed_await_hook_swapper", "concurrent hook swap during CompletePeerAckAwaits").
		WithWaitGroup(&wg).
		StartSimple(func() {
			noop := func(PeerAckAwait) error {
				firedCount.Add(1)
				return nil
			}
			for i := range 64 {
				if i%2 == 0 {
					SetPeerAckAwaitFire(nil)
				} else {
					SetPeerAckAwaitFire(noop)
				}
				if fn := CurrentPeerAckAwaitFire(); fn != nil {
					if err := fn(PeerAckAwait{EventID: "AFE-probe"}); err != nil {
						errCh <- err
					}
				}
				runtime.Gosched()
			}
		})

	for _, eventID := range eventIDs {
		id := eventID
		goroutinelabels.NewGoroutine("agentfeed_await_completer", "concurrent CompletePeerAckAwaits call").
			WithWaitGroup(&wg).
			StartSimple(func() {
				if _, err := CompletePeerAckAwaits(root, id, "worker-race"); err != nil {
					errCh <- err
				}
			})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("unexpected concurrent await completion error: %v", err)
	}
	open, err := ListOpenPeerAckAwaits(root, "coord-race")
	if err != nil {
		t.Fatalf("ListOpenPeerAckAwaits: %v", err)
	}
	if len(open) != 0 {
		t.Fatalf("expected all awaits completed, still open=%d", len(open))
	}
}
