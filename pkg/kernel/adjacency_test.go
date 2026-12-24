package kernel_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/dna"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/kernel"
)

func mustNewURN(t *testing.T, cell, kind, id string) dna.URN {
	t.Helper()
	u, err := dna.NewURN(cell, kind, id)
	if err != nil {
		t.Fatalf("dna.NewURN(%q, %q, %q) failed: %v", cell, kind, id, err)
	}
	return u
}

func TestAdjacencyEngine_BasicGraphOperations(t *testing.T) {
	ctx := context.Background()
	engine := kernel.NewMemoryAdjacencyEngine(nil)

	uA := mustNewURN(t, "kernel", "node", "A")
	uB := mustNewURN(t, "kernel", "node", "B")
	uC := mustNewURN(t, "kernel", "node", "C")

	// Add A -> B
	edgeAB := kernel.Edge{
		Source: uA,
		Target: uB,
		Kind:   "causal",
		Weight: 1.0,
	}
	if err := engine.AddEdge(ctx, edgeAB); err != nil {
		t.Fatalf("AddEdge AB failed: %v", err)
	}

	// Add B -> C
	edgeBC := kernel.Edge{
		Source: uB,
		Target: uC,
		Kind:   "depends_on",
		Weight: 2.5,
	}
	if err := engine.AddEdge(ctx, edgeBC); err != nil {
		t.Fatalf("AddEdge BC failed: %v", err)
	}

	// Verify Outbound
	outA, err := engine.GetOutbound(ctx, uA)
	if err != nil {
		t.Fatalf("GetOutbound A failed: %v", err)
	}
	if len(outA) != 1 || outA[0].Target.String() != uB.String() {
		t.Errorf("expected 1 outbound edge from A to B, got: %v", outA)
	}

	// Verify Inbound
	inC, err := engine.GetInbound(ctx, uC)
	if err != nil {
		t.Fatalf("GetInbound C failed: %v", err)
	}
	if len(inC) != 1 || inC[0].Source.String() != uB.String() {
		t.Errorf("expected 1 inbound edge to C from B, got: %v", inC)
	}

	// Verify DAG has no cycles
	hasCycle, err := engine.HasCycle(ctx)
	if err != nil {
		t.Fatalf("HasCycle check failed: %v", err)
	}
	if hasCycle {
		t.Errorf("expected DAG to have no cycles")
	}

	// Remove Edge
	if err := engine.RemoveEdge(ctx, uA, uB, "causal"); err != nil {
		t.Fatalf("RemoveEdge failed: %v", err)
	}
	outAAfter, err := engine.GetOutbound(ctx, uA)
	if err != nil {
		t.Fatalf("GetOutbound A after remove failed: %v", err)
	}
	if len(outAAfter) != 0 {
		t.Errorf("expected 0 outbound edges after remove, got %d", len(outAAfter))
	}
}

func TestAdjacencyEngine_CycleDetection(t *testing.T) {
	ctx := context.Background()
	engine := kernel.NewMemoryAdjacencyEngine(nil)

	u1 := mustNewURN(t, "cell", "task", "1")
	u2 := mustNewURN(t, "cell", "task", "2")
	u3 := mustNewURN(t, "cell", "task", "3")

	// Build 1 -> 2 -> 3 -> 1
	cycleEdges := []kernel.Edge{
		{Source: u1, Target: u2, Kind: "depends_on"},
		{Source: u2, Target: u3, Kind: "depends_on"},
		{Source: u3, Target: u1, Kind: "depends_on"},
	}
	for _, edge := range cycleEdges {
		if err := engine.AddEdge(ctx, edge); err != nil {
			t.Fatalf("AddEdge(%s -> %s) failed: %v", edge.Source, edge.Target, err)
		}
	}

	hasCycle, err := engine.HasCycle(ctx)
	if err != nil {
		t.Fatalf("HasCycle failed: %v", err)
	}
	if !hasCycle {
		t.Errorf("expected cycle detection to report true")
	}

	cycles, err := engine.DetectCycles(ctx)
	if err != nil {
		t.Fatalf("DetectCycles failed: %v", err)
	}
	if len(cycles) == 0 {
		t.Fatalf("expected detected cycles, got 0")
	}
}

func TestAdjacencyEngine_DetectCyclesFailClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("malformed root URN fails closed", func(t *testing.T) {
		engine := kernel.NewMemoryAdjacencyEngine(nil)
		badSrc := dna.URN{Cell: "bad cell!"}
		goodTgt := mustNewURN(t, "cell", "task", "good-target")
		if err := engine.AddEdge(ctx, kernel.Edge{Source: badSrc, Target: goodTgt, Kind: "depends_on"}); err != nil {
			t.Fatalf("AddEdge failed: %v", err)
		}
		if _, err := engine.DetectCycles(ctx); err == nil || !strings.Contains(err.Error(), "failed to parse URN") {
			t.Fatalf("expected parse URN error from DetectCycles, got %v", err)
		}
		if _, err := engine.HasCycle(ctx); err == nil || !strings.Contains(err.Error(), "failed to parse URN") {
			t.Fatalf("expected parse URN error from HasCycle, got %v", err)
		}
	})

	t.Run("malformed nested target URN fails closed", func(t *testing.T) {
		engine := kernel.NewMemoryAdjacencyEngine(nil)
		goodSrc := mustNewURN(t, "cell", "task", "good-source")
		badTgt := dna.URN{Cell: "bad target!"}
		if err := engine.AddEdge(ctx, kernel.Edge{Source: goodSrc, Target: badTgt, Kind: "depends_on"}); err != nil {
			t.Fatalf("AddEdge failed: %v", err)
		}
		if _, err := engine.DetectCycles(ctx); err == nil || !strings.Contains(err.Error(), "failed to parse URN") {
			t.Fatalf("expected parse URN error on nested target, got %v", err)
		}
	})

	t.Run("canceled context fails closed", func(t *testing.T) {
		engine := kernel.NewMemoryAdjacencyEngine(nil)
		u1 := mustNewURN(t, "cell", "task", "ctx-1")
		u2 := mustNewURN(t, "cell", "task", "ctx-2")
		if err := engine.AddEdge(ctx, kernel.Edge{Source: u1, Target: u2, Kind: "depends_on"}); err != nil {
			t.Fatalf("AddEdge failed: %v", err)
		}
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := engine.DetectCycles(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from DetectCycles, got %v", err)
		}
		if _, err := engine.HasCycle(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from HasCycle, got %v", err)
		}
	})
}

func TestPlaneBoundaryEnforcer(t *testing.T) {
	ctx := context.Background()
	resolver := kernel.NewPlaneMapResolver()
	enforcer := kernel.NewPlaneBoundaryEnforcer(resolver)
	engine := kernel.NewMemoryAdjacencyEngine(enforcer)

	uDraft := mustNewURN(t, "cell", "item", "draft-1")
	uStaged := mustNewURN(t, "cell", "item", "staged-1")
	uPromoted := mustNewURN(t, "cell", "item", "promoted-1")
	uApoptotic := mustNewURN(t, "cell", "item", "apoptotic-1")

	resolver.SetPlane(uDraft, dna.PlaneDraft)
	resolver.SetPlane(uStaged, dna.PlaneStaged)
	resolver.SetPlane(uPromoted, dna.PlanePromoted)
	resolver.SetPlane(uApoptotic, dna.PlaneApoptotic)

	// 1. Apoptotic boundary test: Draft -> Apoptotic should be strictly rejected
	err := engine.AddEdge(ctx, kernel.Edge{
		Source: uDraft,
		Target: uApoptotic,
		Kind:   "relates_to",
	})
	if err == nil {
		t.Errorf("expected error adding edge to apoptotic target, got nil")
	}

	// 2. Draft causal isolation: Draft -> Promoted with "causal" edge without staging should be rejected
	err = engine.AddEdge(ctx, kernel.Edge{
		Source: uDraft,
		Target: uPromoted,
		Kind:   "causal",
	})
	if err == nil {
		t.Errorf("expected error on direct causal link from Draft to Promoted, got nil")
	}

	// 3. Staged -> Promoted with "causal" edge SHOULD be permitted
	err = engine.AddEdge(ctx, kernel.Edge{
		Source: uStaged,
		Target: uPromoted,
		Kind:   "causal",
	})
	if err != nil {
		t.Fatalf("expected Staged -> Promoted causal edge to be permitted, got: %v", err)
	}

	// 4. Promoted -> Draft causal dependency should be strictly rejected
	err = engine.AddEdge(ctx, kernel.Edge{
		Source: uPromoted,
		Target: uDraft,
		Kind:   "depends_on",
	})
	if err == nil {
		t.Errorf("expected error when Promoted depends on Draft, got nil")
	}

	// 5. Non-causal informational reference Draft -> Promoted should be permitted
	err = engine.AddEdge(ctx, kernel.Edge{
		Source: uDraft,
		Target: uPromoted,
		Kind:   "references",
	})
	if err != nil {
		t.Errorf("expected non-causal reference from Draft to Promoted to succeed, got: %v", err)
	}
}

func TestPlaneIsolation(t *testing.T) {
	TestPlaneBoundaryEnforcer(t)
}

func TestAdjacencyEngine_Concurrency(t *testing.T) {
	workerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine := kernel.NewMemoryAdjacencyEngine(nil)

	const workerCount = 10
	const edgesPerWorker = 50

	var wg sync.WaitGroup
	errCh := make(chan error, workerCount)

	for w := 0; w < workerCount; w++ {
		workerID := w
		goroutinelabels.NewGoroutine("adjacency_concurrency_worker", "concurrent adjacency graph stress").
			WithWaitGroup(&wg).
			WithErrorHandler(func(err error) {
				errCh <- err
				cancel()
			}).
			StartWithContext(workerCtx, func(ctx context.Context) error {
				for i := 0; i < edgesPerWorker; i++ {
					if err := ctx.Err(); err != nil {
						return err
					}
					uSrc, err := dna.NewURN("cell", "worker", fmt.Sprintf("node-%d-%d", workerID, i))
					if err != nil {
						return err
					}
					uTgt, err := dna.NewURN("cell", "worker", fmt.Sprintf("node-%d-%d", workerID, i+1))
					if err != nil {
						return err
					}
					if err := engine.AddEdge(ctx, kernel.Edge{
						Source: uSrc,
						Target: uTgt,
						Kind:   "concurrency_test",
					}); err != nil {
						return err
					}
					if _, err := engine.GetOutbound(ctx, uSrc); err != nil {
						return err
					}
				}
				return nil
			})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent adjacency worker failed: %v", err)
	}
}
