package mutation_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/kernel/mutation"
)

func TestGateEngine_HistoryCopyIsolationAndOrdering(t *testing.T) {
	t.Parallel()

	ge := mutation.NewGateEngine()
	if got := ge.History(); len(got) != 0 {
		t.Fatalf("expected empty initial history, got %d entries", len(got))
	}

	var received []mutation.ShockwaveEvent
	var mu sync.Mutex
	ge.Subscribe(func(ev mutation.ShockwaveEvent) {
		mu.Lock()
		received = append(received, ev)
		mu.Unlock()
	})

	ctx := context.Background()
	r1 := ge.EvaluateMutation(ctx, mutation.KernelMutationRequest{
		ObjectID:      "BLI-HIST-1",
		Kind:          mutation.KindBacklogItem,
		CurrentStatus: mutation.StatusOriginated,
		TargetStatus:  mutation.StatusPlanned,
		MilestoneRefs: []string{"MIL-1"},
	})
	if !r1.Allowed || r1.Error != nil {
		t.Fatalf("expected legal transition allowed, got %+v", r1)
	}

	r2 := ge.EvaluateMutation(ctx, mutation.KernelMutationRequest{
		ObjectID:         "BLI-HIST-1",
		Kind:             mutation.KindBacklogItem,
		CurrentStatus:    mutation.StatusInProgress,
		TargetStatus:     mutation.StatusComplete,
		MilestoneRefs:    []string{"MIL-1"},
		CriteriaComplete: true,
	})
	if !r2.Allowed || r2.Error != nil {
		t.Fatalf("expected completion with criteria allowed, got %+v", r2)
	}

	hist := ge.History()
	if len(hist) != 2 {
		t.Fatalf("expected 2 history events, got %d", len(hist))
	}
	if hist[0].ObjectID != "BLI-HIST-1" || !hist[0].Accepted || hist[0].TransitionTo != mutation.StatusPlanned {
		t.Fatalf("unexpected first history event: %+v", hist[0])
	}
	if hist[1].TransitionTo != mutation.StatusComplete || hist[1].RollbackNeeded {
		t.Fatalf("unexpected second history event: %+v", hist[1])
	}

	// Mutating the returned slice must not mutate internal engine history.
	hist[0].ObjectID = "MUTATED"
	fresh := ge.History()
	if fresh[0].ObjectID != "BLI-HIST-1" {
		t.Fatalf("history returned non-isolated slice: got %q", fresh[0].ObjectID)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 {
		t.Fatalf("expected listener to observe 2 events, got %d", len(received))
	}
}

func TestGateEngine_NegativeBoundariesAndMatrixKinds(t *testing.T) {
	t.Parallel()

	ge := mutation.NewGateEngine()

	// Nil context must not panic and must enforce matrices normally.
	//nolint:staticcheck // intentional nil-context boundary check
	reqRes := ge.EvaluateMutation(nil, mutation.KernelMutationRequest{
		ObjectID:      "REQ-BOUND-1",
		Kind:          mutation.KindRequirement,
		CurrentStatus: mutation.StatusOriginated,
		TargetStatus:  mutation.StatusActive,
	})
	if !reqRes.Allowed || reqRes.Error != nil {
		t.Fatalf("expected requirement originated->active allowed, got %+v", reqRes)
	}

	// Requirement illegal transition fails closed.
	badReq := ge.EvaluateMutation(context.Background(), mutation.KernelMutationRequest{
		ObjectID:      "REQ-BOUND-2",
		Kind:          mutation.KindRequirement,
		CurrentStatus: mutation.StatusComplete,
		TargetStatus:  mutation.StatusActive,
	})
	if badReq.Allowed || !errors.Is(badReq.Error, mutation.ErrInvalidStatusTransition) {
		t.Fatalf("expected ErrInvalidStatusTransition for requirement complete->active, got %+v", badReq)
	}

	// Unknown/unregistered kind bypasses matrix check and emits accepted shockwave.
	unkRes := ge.EvaluateMutation(context.Background(), mutation.KernelMutationRequest{
		ObjectID:      "GOAL-BOUND-1",
		Kind:          mutation.KindGoal,
		CurrentStatus: mutation.StatusOriginated,
		TargetStatus:  mutation.StatusActive,
	})
	if !unkRes.Allowed || unkRes.Error != nil {
		t.Fatalf("expected unregistered kind transition allowed, got %+v", unkRes)
	}

	// Canceled context records rollback event in history.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledRes := ge.EvaluateMutation(cancelCtx, mutation.KernelMutationRequest{
		ObjectID:      "BLI-CANCELED",
		Kind:          mutation.KindBacklogItem,
		CurrentStatus: mutation.StatusConceptual,
		TargetStatus:  mutation.StatusOriginated,
	})
	if canceledRes.Allowed || !errors.Is(canceledRes.Error, context.Canceled) {
		t.Fatalf("expected context.Canceled failure, got %+v", canceledRes)
	}

	hist := ge.History()
	if len(hist) != 4 || !hist[3].RollbackNeeded || hist[3].Accepted {
		t.Fatalf("expected 4 history events with final rollback, got %+v", hist)
	}
}

func TestGateEngine_ConcurrentEvaluateSubscribeHistory(t *testing.T) {
	t.Parallel()

	ge := mutation.NewGateEngine()
	const workers = 8
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("mutation_test", "concurrent_eval").StartSimple(func() {
			defer wg.Done()
			ge.Subscribe(func(mutation.ShockwaveEvent) {})
			res := ge.EvaluateMutation(context.Background(), mutation.KernelMutationRequest{
				ObjectID:      "PRI-CONC",
				Kind:          mutation.KindPriorityPlan,
				CurrentStatus: mutation.StatusOriginated,
				TargetStatus:  mutation.StatusGrooming,
			})
			if !res.Allowed || res.Error != nil {
				errCh <- res.Error
			}
			hist := ge.History()
			if len(hist) == 0 {
				errCh <- errors.New("expected non-empty history after evaluate")
			}
		})
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent evaluate failed: %v", err)
	}

	if got := len(ge.History()); got != workers {
		t.Fatalf("expected %d recorded events, got %d", workers, got)
	}
}
