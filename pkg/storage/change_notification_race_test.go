package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

const changeNotifyRaceTimeout = 10 * time.Second

// TestExecuteChangeNotification_MapIsolationRaceFree verifies the Three-Fold Proof for
// isolating objectData across async changeNotificationHandler dispatch and shockwave broadcast:
// 1. Static Floor Invariant: nil map safety and deep-clone snapshot isolation.
// 2. Operational Dynamic Proof: high-contention concurrent CreateCASVisible + notify under -race.
// 3. Negative Adversarial Boundary: aggressive post-return caller mutations during active async reads.
func TestExecuteChangeNotification_MapIsolationRaceFree(t *testing.T) {
	prevHandler := GetChangeNotificationHandler()
	t.Cleanup(func() { SetChangeNotificationHandler(prevHandler) })

	t.Run("static_floor_nil_and_snapshot_isolation", testChangeNotificationStaticFloor)
	t.Run("operational_dynamic_concurrent_create_and_notify", testChangeNotificationOperationalDynamic)
	t.Run("negative_adversarial_post_return_caller_mutation", testChangeNotificationNegativeAdversarial)
}

func testChangeNotificationStaticFloor(t *testing.T) {
	ctx := context.Background()

	// Nil map must be handled safely without panic and delivered as nil.
	nilDelivered := make(chan map[string]any, 1)
	SetChangeNotificationHandler(func(_ context.Context, _, _, _ string, data map[string]any) error {
		nilDelivered <- data
		return nil
	})
	executeChangeNotificationWithHashes(ctx, OpDelete, objects.KindBacklogItem, "BLI-NIL-1", "", "", nil)
	gotNil := waitMapFromChan(t, nilDelivered, "nil objectData delivery")
	if gotNil != nil {
		t.Fatalf("expected nil map delivery, got %#v", gotNil)
	}

	// Non-nil nested map must be deep-cloned for both async handler and shockwave bus.
	busReceived := make(chan MutationEvent, 1)
	sub := InvalidationSubscriberFunc(func(_ context.Context, ev MutationEvent) error {
		if ev.ID == "BLI-ISO-1" {
			busReceived <- ev
		}
		return nil
	})
	SubscribeInvalidation(sub)
	t.Cleanup(func() { UnsubscribeInvalidation(sub) })

	handlerGate := make(chan struct{})
	handlerReceived := make(chan map[string]any, 1)
	SetChangeNotificationHandler(func(_ context.Context, _, _, id string, data map[string]any) error {
		if id != "BLI-ISO-1" {
			return nil
		}
		<-handlerGate
		handlerReceived <- data
		return nil
	})

	callerObj := newNestedObjectFixture("BLI-ISO-1", "exploring")
	executeChangeNotificationWithHashes(ctx, OpCreate, objects.KindBacklogItem, "BLI-ISO-1", "", "", callerObj)

	// Mutate every container level on the caller's map before unblocking the async handler.
	mutateNestedObjectFixture(callerObj, "mutated-after-return")
	close(handlerGate)

	gotHandler := waitMapFromChan(t, handlerReceived, "async handler snapshot")
	assertNestedObjectFixtureOriginal(t, gotHandler, "BLI-ISO-1", "exploring")

	select {
	case ev := <-busReceived:
		assertNestedObjectFixtureOriginal(t, ev.ObjectData, "BLI-ISO-1", "exploring")
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatal("timed out waiting for shockwave bus event")
	}
}

func testChangeNotificationOperationalDynamic(t *testing.T) {
	testRoot := filepath.Join(t.TempDir(), "change-notify-race-dynamic")
	MustEnsureProcessSpecsLayout(t, testRoot)

	store, err := NewFileObjectStorageForTest(testRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := store.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("store.Shutdown: %v", shutdownErr)
		}
		if teardownErr := RunProjectTestTeardown(TempProjectTeardown(testRoot, store)); teardownErr != nil {
			t.Errorf("teardown: %v", teardownErr)
		}
	})

	const (
		workerCount   = 4
		itemsPerBatch = 5
		totalItems    = workerCount * itemsPerBatch
	)

	var (
		receivedCount atomic.Int64
		inspectErrCh  = make(chan error, totalItems*4)
		allDone       = make(chan struct{})
		doneOnce      sync.Once
	)

	SetChangeNotificationHandler(func(_ context.Context, op, kind, id string, data map[string]any) error {
		if data != nil {
			if _, marshalErr := json.Marshal(data); marshalErr != nil {
				inspectErrCh <- fmt.Errorf("marshal %s %s %s: %w", op, kind, id, marshalErr)
			}
			for k, v := range data {
				if k == "" && v != nil {
					inspectErrCh <- fmt.Errorf("unexpected empty key for %s", id)
				}
			}
		}
		if op == OpCreate && receivedCount.Add(1) >= totalItems {
			doneOnce.Do(func() { close(allDone) })
		}
		return nil
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := &pkgctx.SecurityContext{AccountID: "ACC-SYSTEM"}

	var wg sync.WaitGroup
	for w := 0; w < workerCount; w++ {
		workerIdx := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("storage_race_test", fmt.Sprintf("create-cas-visible-worker-%d", workerIdx)).
			StartSimple(func() {
				defer wg.Done()
				for i := 0; i < itemsPerBatch; i++ {
					id := fmt.Sprintf("BLI-RACE-%02d-%02d", workerIdx, i)
					obj := map[string]any{
						objects.FieldKeyID:          id,
						objects.FieldKeyKind:        objects.KindBacklogItem,
						objects.FieldKeyTitle:       fmt.Sprintf("Race isolation item %s", id),
						objects.FieldKeyStatus:      objects.ObjectStatusExploring,
						objects.FieldKeyPriority:    "medium",
						objects.FieldKeyNamespaceID: validation.DefaultNamespaceKernel,
						"metadata": map[string]any{
							"worker": workerIdx,
							"tags":   []string{"alpha", "beta"},
						},
					}
					CreateCASVisible(t, store, ctx, secCtx, obj, "")
					// Immediately mutate caller map post-create to exercise race isolation.
					obj[objects.FieldKeyStatus] = "post_create_mutated"
					if meta, ok := obj["metadata"].(map[string]any); ok {
						meta["worker"] = -1
						if tags, ok := meta["tags"].([]string); ok && len(tags) > 0 {
							tags[0] = "mutated"
						}
					}
				}
			})
	}
	wg.Wait()

	select {
	case <-allDone:
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatalf("timed out waiting for async create notifications: got %d, want >= %d", receivedCount.Load(), totalItems)
	}

	close(inspectErrCh)
	for inspectErr := range inspectErrCh {
		t.Errorf("async handler inspection error: %v", inspectErr)
	}
}

func testChangeNotificationNegativeAdversarial(t *testing.T) {
	const (
		dispatchCount = 24
		mutateRounds  = 25
	)

	ctx := context.Background()
	handlerStarted := make(chan struct{}, dispatchCount)
	allowRead := make(chan struct{})
	handlerErrors := make(chan error, dispatchCount)
	var doneWG sync.WaitGroup
	doneWG.Add(dispatchCount)

	SetChangeNotificationHandler(func(_ context.Context, _, _, id string, data map[string]any) error {
		defer doneWG.Done()
		handlerStarted <- struct{}{}
		<-allowRead

		for round := 0; round < mutateRounds; round++ {
			if _, err := json.Marshal(data); err != nil {
				handlerErrors <- fmt.Errorf("id=%s round=%d marshal failed: %w", id, round, err)
				return nil
			}
			if err := verifyNestedObjectFixtureOriginal(data, id, "active"); err != nil {
				handlerErrors <- fmt.Errorf("id=%s round=%d snapshot corrupted: %w", id, round, err)
				return nil
			}
		}
		return nil
	})

	callerMaps := make([]map[string]any, dispatchCount)
	for i := 0; i < dispatchCount; i++ {
		id := fmt.Sprintf("BLI-ADV-%02d", i)
		callerMaps[i] = newNestedObjectFixture(id, "active")
		executeChangeNotificationWithHashes(ctx, OpUpdate, objects.KindBacklogItem, id, "", "", callerMaps[i])
	}

	for i := 0; i < dispatchCount; i++ {
		select {
		case <-handlerStarted:
		case <-time.After(changeNotifyRaceTimeout):
			t.Fatalf("timed out waiting for adversarial handler %d/%d to start", i+1, dispatchCount)
		}
	}

	// Release async readers while caller aggressively mutates every map level concurrently.
	close(allowRead)
	for round := 0; round < mutateRounds; round++ {
		marker := fmt.Sprintf("adversarial-round-%d", round)
		for i := range callerMaps {
			mutateNestedObjectFixture(callerMaps[i], marker)
			callerMaps[i][fmt.Sprintf("extra_%d", round)] = marker
			delete(callerMaps[i], fmt.Sprintf("extra_%d", round-1))
		}
	}

	doneCh := make(chan struct{})
	goroutinelabels.NewGoroutine("storage_race_test", "wait-adversarial-handlers").StartSimple(func() {
		doneWG.Wait()
		close(doneCh)
	})

	select {
	case <-doneCh:
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatal("timed out waiting for adversarial handlers to finish")
	}

	close(handlerErrors)
	for err := range handlerErrors {
		t.Error(err)
	}
}

func newNestedObjectFixture(id, status string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: status,
		"nested": map[string]any{
			"owner": "orig-owner",
			"items": []any{
				map[string]any{"label": "orig-item"},
			},
		},
		"labels":   map[string]string{"env": "prod"},
		"tags":     []string{"t1", "t2"},
		"entries":  []map[string]any{{"k": "v1"}},
		"raw_copy": []byte("orig-bytes"),
	}
}

func mutateNestedObjectFixture(obj map[string]any, marker string) {
	obj[objects.FieldKeyStatus] = marker
	if nested, ok := obj["nested"].(map[string]any); ok {
		nested["owner"] = marker
		if items, ok := nested["items"].([]any); ok && len(items) > 0 {
			if first, ok := items[0].(map[string]any); ok {
				first["label"] = marker
			}
		}
	}
	if labels, ok := obj["labels"].(map[string]string); ok {
		labels["env"] = marker
	}
	if tags, ok := obj["tags"].([]string); ok && len(tags) > 0 {
		tags[0] = marker
	}
	if entries, ok := obj["entries"].([]map[string]any); ok && len(entries) > 0 {
		entries[0]["k"] = marker
	}
	if raw, ok := obj["raw_copy"].([]byte); ok && len(raw) > 0 {
		raw[0] = 'X'
	}
}

func assertNestedObjectFixtureOriginal(t *testing.T, obj map[string]any, wantID, wantStatus string) {
	t.Helper()
	if err := verifyNestedObjectFixtureOriginal(obj, wantID, wantStatus); err != nil {
		t.Fatal(err)
	}
}

func verifyNestedObjectFixtureOriginal(obj map[string]any, wantID, wantStatus string) error {
	if got := objects.GetString(obj, objects.FieldKeyID); got != wantID {
		return fmt.Errorf("id=%q want %q", got, wantID)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != wantStatus {
		return fmt.Errorf("status=%q want %q", got, wantStatus)
	}
	nested, ok := obj["nested"].(map[string]any)
	if !ok || nested["owner"] != "orig-owner" {
		return fmt.Errorf("nested.owner mutated: %#v", obj["nested"])
	}
	items, ok := nested["items"].([]any)
	if !ok || len(items) == 0 {
		return fmt.Errorf("nested.items invalid: %#v", nested["items"])
	}
	first, ok := items[0].(map[string]any)
	if !ok || first["label"] != "orig-item" {
		return fmt.Errorf("nested.items[0].label mutated: %#v", items[0])
	}
	if labels, ok := obj["labels"].(map[string]string); !ok || labels["env"] != "prod" {
		return fmt.Errorf("labels.env mutated: %#v", obj["labels"])
	}
	if tags, ok := obj["tags"].([]string); !ok || len(tags) < 1 || tags[0] != "t1" {
		return fmt.Errorf("tags[0] mutated: %#v", obj["tags"])
	}
	if entries, ok := obj["entries"].([]map[string]any); !ok || len(entries) < 1 || entries[0]["k"] != "v1" {
		return fmt.Errorf("entries[0].k mutated: %#v", obj["entries"])
	}
	if raw, ok := obj["raw_copy"].([]byte); !ok || string(raw) != "orig-bytes" {
		return fmt.Errorf("raw_copy mutated: %#v", obj["raw_copy"])
	}
	return nil
}

func waitMapFromChan(t *testing.T, ch <-chan map[string]any, desc string) map[string]any {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatalf("timed out waiting for %s", desc)
		return nil
	}
}

type blockedChangeNotificationFixture struct {
	release   func()
	completed *atomic.Bool
}

func startBlockedChangeNotification(t *testing.T, op, id string) *blockedChangeNotificationFixture {
	t.Helper()
	prevHandler := GetChangeNotificationHandler()
	started := make(chan struct{})
	releaseCh := make(chan struct{})
	var (
		startOnce   sync.Once
		releaseOnce sync.Once
		completed   atomic.Bool
	)
	closeRelease := func() { releaseOnce.Do(func() { close(releaseCh) }) }
	t.Cleanup(func() {
		closeRelease()
		WaitChangeNotificationsForTest(changeNotifyRaceTimeout)
		SetChangeNotificationHandler(prevHandler)
	})

	SetChangeNotificationHandler(func(_ context.Context, _, _, gotID string, _ map[string]any) error {
		if gotID != id {
			return nil
		}
		startOnce.Do(func() { close(started) })
		<-releaseCh
		completed.Store(true)
		return nil
	})

	executeChangeNotificationWithHashes(
		context.Background(),
		op,
		objects.KindBacklogItem,
		id,
		"",
		"",
		newNestedObjectFixture(id, "active"),
	)

	select {
	case <-started:
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatalf("timed out waiting for async changeNotificationHandler %s to start", id)
	}

	return &blockedChangeNotificationFixture{
		release:   closeRelease,
		completed: &completed,
	}
}

func assertBlockedUntilRelease[T any](t *testing.T, label string, release func(), fn func() T) T {
	t.Helper()
	started := make(chan struct{})
	resCh := make(chan T, 1)
	goroutinelabels.NewGoroutine("storage_race_test", label).StartSimple(func() {
		close(started)
		resCh <- fn()
	})
	select {
	case <-started:
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatalf("timed out waiting for %s goroutine to start", label)
	}
	select {
	case got := <-resCh:
		t.Fatalf("%s returned early (%v) before blocked handler was released", label, got)
	default:
	}
	release()
	select {
	case res := <-resCh:
		return res
	case <-time.After(changeNotifyRaceTimeout):
		t.Fatalf("timed out waiting for %s to complete after handler release", label)
		var zero T
		return zero
	}
}

// TestWaitChangeNotificationsForTest_DrainsInFlightHandler verifies that
// WaitChangeNotificationsForTest blocks while an async changeNotificationHandler is in flight
// and returns true only after the handler finishes.
func TestWaitChangeNotificationsForTest_DrainsInFlightHandler(t *testing.T) {
	fix := startBlockedChangeNotification(t, OpCreate, "BLI-DRAIN-INFLIGHT-1")

	drained := assertBlockedUntilRelease(t, "wait-change-notifications-inflight", fix.release, func() bool {
		return WaitChangeNotificationsForTest(5 * time.Second)
	})
	if !drained {
		t.Fatal("expected WaitChangeNotificationsForTest to return true after handler release")
	}
	if !fix.completed.Load() {
		t.Fatal("expected changeNotificationHandler post-work completion flag to be set after drain")
	}
}

// TestWaitChangeNotificationsForTest_TeardownDrainsBeforeReturn verifies that
// RunProjectTestTeardown drains any in-flight async changeNotificationHandler before returning.
func TestWaitChangeNotificationsForTest_TeardownDrainsBeforeReturn(t *testing.T) {
	testRoot := t.TempDir()
	fix := startBlockedChangeNotification(t, OpCreate, "BLI-TEARDOWN-DRAIN-1")

	teardownErr := assertBlockedUntilRelease(t, "run-project-teardown-drain", fix.release, func() error {
		return RunProjectTestTeardown(TempProjectTeardown(testRoot, nil))
	})
	if teardownErr != nil {
		t.Fatalf("RunProjectTestTeardown returned unexpected error: %v", teardownErr)
	}
	if !fix.completed.Load() {
		t.Fatal("expected changeNotificationHandler completion flag to be true when RunProjectTestTeardown returned")
	}
}

// TestWaitChangeNotificationsForTest_NegativeTimeoutBoundary verifies the fail-closed bounded wait
// when a handler remains blocked past the timeout, and verifies subsequent drain succeeds without
// deadlock or WaitGroup reuse panic once released.
func TestWaitChangeNotificationsForTest_NegativeTimeoutBoundary(t *testing.T) {
	fix := startBlockedChangeNotification(t, OpUpdate, "BLI-TIMEOUT-BOUNDARY-1")

	if drained := WaitChangeNotificationsForTest(25 * time.Millisecond); drained {
		t.Fatal("expected WaitChangeNotificationsForTest to return false when handler exceeds timeout")
	}
	if fix.completed.Load() {
		t.Fatal("expected blocked handler not to have completed before release")
	}

	fix.release()

	if drained := WaitChangeNotificationsForTest(5 * time.Second); !drained {
		t.Fatal("expected WaitChangeNotificationsForTest to return true after blocked handler was released")
	}
	if !fix.completed.Load() {
		t.Fatal("expected handler completion flag to be set after release and drain")
	}
	if drained := WaitChangeNotificationsForTest(0); !drained {
		t.Fatal("expected WaitChangeNotificationsForTest(0) with default timeout to return true when idle")
	}
}
