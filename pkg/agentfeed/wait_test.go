package agentfeed

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestRegisterAndClearWait_EmitsFeedEventAndSignalsSubscribedSeatOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	wait, err := RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-1",
		ConditionKind: WaitConditionJob,
		ConditionRef:  "ci-run-42",
		ClearedBy:     "ci-bot",
		ExpiresAt:     now.Add(30 * time.Minute),
		Subscribers:   []string{"worker-1"},
		Now:           now,
	})
	require.NoError(t, err)
	require.True(t, wait.IsLive(now.Add(5*time.Minute)))
	require.False(t, wait.IsLive(now.Add(30*time.Minute)))
	require.True(t, HasLiveSeatWait(root, "worker-1", now.Add(5*time.Minute)))
	require.Contains(t, LiveWaitObjectIDs(root, now.Add(5*time.Minute)), "BLI-WAIT-1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan TailEvent, 4)
	ready := make(chan struct{})
	followErr := make(chan error, 1)
	goroutinelabels.NewGoroutine("wait_test_follow", "follow wait_cleared feed event").StartSimple(func() {
		followErr <- FollowEvents(ctx, root, FollowFilter{
			SkipInitialBacklog: true,
			EventTypes:         []string{FeedEventTypeWaitCleared},
			ToAgentID:          "worker-1",
			PollInterval:       10 * time.Millisecond,
			OnReady:            func() { close(ready) },
		}, func(ev TailEvent) error {
			received <- ev
			return nil
		})
	})
	<-ready

	clearRes, err := ClearWait(root, ClearWaitInput{
		WaitID: wait.ID,
		Actor:  "ci-bot",
		Reason: "build passed",
		Now:    now.Add(10 * time.Minute),
	})
	require.NoError(t, err)
	require.False(t, clearRes.AlreadyClosed)
	require.False(t, clearRes.Expired)
	require.Equal(t, WaitStatusCleared, clearRes.Wait.Status)
	require.Len(t, clearRes.EmittedEventIDs, 1)

	select {
	case ev := <-received:
		require.Equal(t, FeedEventTypeWaitCleared, ev.EventType)
		require.Equal(t, "worker-1", ev.ToAgentID)
		require.Equal(t, "ci-bot", ev.AgentID)
		require.Contains(t, ev.Message, wait.ID)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for wait_cleared feed event")
	}

	// Second clear is idempotent and must not re-signal the seat.
	secondRes, err := ClearWait(root, ClearWaitInput{
		WaitID: wait.ID,
		Actor:  "ci-bot",
		Now:    now.Add(11 * time.Minute),
	})
	require.NoError(t, err)
	require.True(t, secondRes.AlreadyClosed)
	require.Empty(t, secondRes.EmittedEventIDs)

	cancel()
	require.NoError(t, <-followErr)

	// Subscribed seat sees wait_cleared in inbox; clearer is not stuck in outbox.
	workerSnap, err := LoadCorrespondence(root, Seat{AgentID: "worker-1"}, 10)
	require.NoError(t, err)
	require.Len(t, workerSnap.InboxUnacked, 1)
	require.Equal(t, FeedEventTypeWaitCleared, workerSnap.InboxUnacked[0].EventType)

	ciSnap, err := LoadCorrespondence(root, Seat{AgentID: "ci-bot"}, 10)
	require.NoError(t, err)
	require.Empty(t, ciSnap.OutboxAwaitingPeerAck)
	require.False(t, HasLiveSeatWait(root, "worker-1", now.Add(12*time.Minute)))
}

func TestWait_NegativeBoundaries(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	// Missing target
	_, err := RegisterWait(root, WaitInput{
		ConditionKind: WaitConditionMessage,
		ClearedBy:     "peer-1",
		ExpiresAt:     now.Add(time.Hour),
		Now:           now,
	})
	require.Error(t, err)

	// Invalid condition kind
	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: "unsupported",
		ClearedBy:     "peer-1",
		ExpiresAt:     now.Add(time.Hour),
		Now:           now,
	})
	require.Error(t, err)

	// Missing cleared_by
	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: WaitConditionPerson,
		ExpiresAt:     now.Add(time.Hour),
		Now:           now,
	})
	require.Error(t, err)

	// Missing or past expiry
	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: WaitConditionDate,
		ClearedBy:     "scheduler",
		Now:           now,
	})
	require.Error(t, err)

	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(-time.Minute),
		Now:           now,
	})
	require.Error(t, err)

	// Valid registration
	w, err := RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: WaitConditionPerson,
		ClearedBy:     "operator",
		ExpiresAt:     now.Add(10 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	// Empty actor / unauthorized actor / unknown wait ID
	_, err = ClearWait(root, ClearWaitInput{WaitID: w.ID, Actor: "", Now: now.Add(time.Minute)})
	require.Error(t, err)
	_, err = ClearWait(root, ClearWaitInput{WaitID: w.ID, Actor: "rogue-seat", Now: now.Add(time.Minute)})
	require.Error(t, err)
	_, err = ClearWait(root, ClearWaitInput{WaitID: "WAIT-does-not-exist", Actor: "operator", Now: now.Add(time.Minute)})
	require.Error(t, err)

	// Clearing after expiry marks expired and emits no wait_cleared event.
	expRes, err := ClearWait(root, ClearWaitInput{
		WaitID: w.ID,
		Actor:  "operator",
		Now:    now.Add(15 * time.Minute),
	})
	require.NoError(t, err)
	require.True(t, expRes.Expired)
	require.Equal(t, WaitStatusExpired, expRes.Wait.Status)
	require.Empty(t, expRes.EmittedEventIDs)
}

func TestClearWait_ConcurrentSignalledOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	w, err := RegisterWait(root, WaitInput{
		SeatID:        "worker-1",
		ConditionKind: WaitConditionMessage,
		ClearedBy:     "peer-2",
		ExpiresAt:     now.Add(time.Hour),
		Now:           now,
	})
	require.NoError(t, err)

	const callers = 6
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		totalEvents int
	)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("wait_test_clear", "concurrent clear wait caller").StartSimple(func() {
			defer wg.Done()
			res, cErr := ClearWait(root, ClearWaitInput{
				WaitID: w.ID,
				Actor:  "peer-2",
				Now:    now.Add(time.Minute),
			})
			require.NoError(t, cErr)
			mu.Lock()
			totalEvents += len(res.EmittedEventIDs)
			mu.Unlock()
		})
	}
	wg.Wait()
	require.Equal(t, 1, totalEvents)
}

func TestObjectHasLiveWait_AndExpireWaits(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	require.False(t, ObjectHasLiveWait(nil, now))
	require.True(t, ObjectHasLiveWait(map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusWaiting,
	}, now))
	require.True(t, ObjectHasLiveWait(map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
		objects.FieldKeyWaitState: map[string]any{
			objects.FieldKeyStatus: WaitStatusOpen,
			"expires_at":           now.Add(5 * time.Minute).Format(time.RFC3339),
		},
	}, now))
	require.False(t, ObjectHasLiveWait(map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
		objects.FieldKeyWaitState: map[string]any{
			objects.FieldKeyStatus: WaitStatusOpen,
			"expires_at":           now.Add(-time.Minute).Format(time.RFC3339),
		},
	}, now))
	require.False(t, ObjectHasLiveWait(map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
		objects.FieldKeyWaitState: map[string]any{
			objects.FieldKeyStatus: WaitStatusOpen,
			"expires_at":           "not-a-timestamp",
		},
	}, now))

	root := t.TempDir()
	_, err := RegisterWait(root, WaitInput{
		SeatID:        "worker-exp",
		ConditionKind: WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(2 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)
	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-live",
		ConditionKind: WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(20 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	expired, err := ExpireWaits(root, now.Add(5*time.Minute))
	require.NoError(t, err)
	require.Len(t, expired, 1)
	require.Equal(t, "worker-exp", expired[0].SeatID)

	live, err := ListLiveWaits(root, now.Add(5*time.Minute))
	require.NoError(t, err)
	require.Len(t, live, 1)
	require.Equal(t, "worker-live", live[0].SeatID)
}

func TestWaitWatcherPIDLivenessAndExpiry(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)

	origFn := watcherProcessAliveFn
	t.Cleanup(func() { watcherProcessAliveFn = origFn })
	alivePID := 4242
	deadPID := 999999
	watcherProcessAliveFn = func(pid int) bool { return pid == alivePID }

	_, err := RegisterWait(root, WaitInput{
		SeatID:        "worker-alive",
		ConditionKind: WaitConditionJob,
		ClearedBy:     "watcher",
		ExpiresAt:     now.Add(15 * time.Minute),
		WatcherPID:    alivePID,
		Now:           now,
	})
	require.NoError(t, err)

	_, err = RegisterWait(root, WaitInput{
		SeatID:        "worker-dead",
		ConditionKind: WaitConditionJob,
		ClearedBy:     "watcher",
		ExpiresAt:     now.Add(15 * time.Minute),
		WatcherPID:    deadPID,
		Now:           now,
	})
	require.NoError(t, err)

	require.True(t, HasLiveSeatWait(root, "worker-alive", now.Add(time.Minute)))
	require.False(t, HasLiveSeatWait(root, "worker-dead", now.Add(time.Minute)))

	expired, err := ExpireWaits(root, now.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, expired, 1)
	require.Equal(t, "worker-dead", expired[0].SeatID)
}
