package consensus

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestVectorClock_OperationsAndCausalRelations(t *testing.T) {
	if got := CausalEqual.String(); got != "equal" {
		t.Fatalf("expected equal, got %q", got)
	}
	if got := CausalBefore.String(); got != "before" {
		t.Fatalf("expected before, got %q", got)
	}
	if got := CausalAfter.String(); got != "after" {
		t.Fatalf("expected after, got %q", got)
	}
	if got := CausalConcurrent.String(); got != "concurrent" {
		t.Fatalf("expected concurrent, got %q", got)
	}
	if got := CausalRelation(99).String(); got != "unknown" {
		t.Fatalf("expected unknown, got %q", got)
	}

	vcA := NewVectorClock()
	vcB := NewVectorClock()
	if vcA.Compare(vcB) != CausalEqual {
		t.Fatalf("expected empty clocks to be CausalEqual")
	}

	if err := vcA.Tick("node-a"); err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if vcA.Compare(vcB) != CausalAfter || vcB.Compare(vcA) != CausalBefore {
		t.Fatalf("expected vcA after vcB")
	}

	if err := vcB.Tick("node-b"); err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	if vcA.Compare(vcB) != CausalConcurrent {
		t.Fatalf("expected CausalConcurrent, got %s", vcA.Compare(vcB))
	}

	vcMerged := vcA.Clone()
	vcMerged.Merge(vcB)
	if vcMerged.Get("node-a") != 1 || vcMerged.Get("node-b") != 1 || vcMerged.Sum() != 2 {
		t.Fatalf("unexpected merged clock snapshot: %v", vcMerged.Snapshot())
	}
	if vcMerged.Compare(vcA) != CausalAfter || vcMerged.Compare(vcB) != CausalAfter {
		t.Fatalf("expected merged clock to dominate both inputs")
	}
}

func TestVectorClock_NegativeAndDefensiveBoundaries(t *testing.T) {
	var nilClock *VectorClock
	if nilClock.Clone() != nil {
		t.Fatalf("expected nil Clone for nil VectorClock")
	}
	if len(nilClock.Snapshot()) != 0 || nilClock.Get("x") != 0 || nilClock.Sum() != 0 {
		t.Fatalf("expected zero values for nil VectorClock")
	}
	if err := nilClock.Tick("node-a"); err == nil {
		t.Fatalf("expected error ticking nil VectorClock")
	}
	if err := nilClock.Validate(); err == nil {
		t.Fatalf("expected error validating nil VectorClock")
	}
	nilClock.Merge(NewVectorClock())

	vc := NewVectorClock()
	if err := vc.Tick("   "); !errors.Is(err, ErrEmptyNodeID) {
		t.Fatalf("expected ErrEmptyNodeID, got %v", err)
	}

	if _, err := NewVectorClockFromMap(map[string]uint64{"": 1}); !errors.Is(err, ErrEmptyNodeID) {
		t.Fatalf("expected ErrEmptyNodeID from map, got %v", err)
	}

	maxClock, err := NewVectorClockFromMap(map[string]uint64{
		"node-a": math.MaxUint64,
		"node-b": 5,
	})
	if err != nil {
		t.Fatalf("NewVectorClockFromMap failed: %v", err)
	}
	if err := maxClock.Tick("node-a"); !errors.Is(err, ErrClockOverflow) {
		t.Fatalf("expected ErrClockOverflow, got %v", err)
	}
	if maxClock.Sum() != math.MaxUint64 {
		t.Fatalf("expected saturating MaxUint64 sum, got %d", maxClock.Sum())
	}

	badClock := &VectorClock{clocks: map[string]uint64{"  ": 1}}
	if err := badClock.Validate(); !errors.Is(err, ErrEmptyNodeID) {
		t.Fatalf("expected ErrEmptyNodeID on Validate, got %v", err)
	}

	snap := maxClock.Snapshot()
	snap["node-a"] = 0
	if maxClock.Get("node-a") != math.MaxUint64 {
		t.Fatalf("Snapshot mutation leaked into VectorClock")
	}
}

func TestForkDetector_LinearProgressionAndConvergence(t *testing.T) {
	detector := NewForkDetector()

	c1, err := NewVectorClockFromMap(map[string]uint64{"n1": 1})
	if err != nil {
		t.Fatalf("clock init: %v", err)
	}
	c2, err := NewVectorClockFromMap(map[string]uint64{"n1": 1, "n2": 1})
	if err != nil {
		t.Fatalf("clock init: %v", err)
	}

	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-us",
		PartitionID: "p-1",
		StateHash:   "hash-v1",
		Epoch:       1,
		Clock:       c1,
	}); err != nil {
		t.Fatalf("RecordPartitionState p-1: %v", err)
	}
	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-eu",
		PartitionID: "p-2",
		StateHash:   "hash-v2",
		Epoch:       2,
		Clock:       c2,
	}); err != nil {
		t.Fatalf("RecordPartitionState p-2: %v", err)
	}
	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-ap",
		PartitionID: "p-3",
		StateHash:   "hash-v2",
		Epoch:       2,
		Clock:       c2.Clone(),
	}); err != nil {
		t.Fatalf("RecordPartitionState p-3: %v", err)
	}

	report := detector.DetectForks()
	if report.Detected {
		t.Fatalf("expected no fork for linear progression + converged equal clock, got %+v", report.Divergences)
	}
	if len(report.Partitions) != 3 {
		t.Fatalf("expected 3 partitions, got %d", len(report.Partitions))
	}
}

func TestForkDetector_ConcurrentDivergenceAndEquivocation(t *testing.T) {
	detector := NewForkDetector()

	clockLeft, err := NewVectorClockFromMap(map[string]uint64{"n1": 2, "n2": 1})
	if err != nil {
		t.Fatalf("init clockLeft: %v", err)
	}
	clockRight, err := NewVectorClockFromMap(map[string]uint64{"n1": 1, "n2": 2})
	if err != nil {
		t.Fatalf("init clockRight: %v", err)
	}

	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-a",
		PartitionID: "part-1",
		StateHash:   "hash-a",
		Epoch:       3,
		Clock:       clockLeft,
		ObservedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("record left: %v", err)
	}
	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-b",
		PartitionID: "part-2",
		StateHash:   "hash-b",
		Epoch:       3,
		Clock:       clockRight,
	}); err != nil {
		t.Fatalf("record right: %v", err)
	}

	report := detector.DetectForks()
	if !report.Detected || len(report.Divergences) != 1 {
		t.Fatalf("expected 1 concurrent divergence, got detected=%v count=%d", report.Detected, len(report.Divergences))
	}
	if report.Divergences[0].Relation != CausalConcurrent {
		t.Fatalf("expected CausalConcurrent, got %s", report.Divergences[0].Relation)
	}

	detector.Reset()
	if len(detector.SnapshotPartitions()) != 0 {
		t.Fatalf("expected empty partitions after Reset")
	}

	equalClock, err := NewVectorClockFromMap(map[string]uint64{"n1": 4, "n2": 4})
	if err != nil {
		t.Fatalf("init equalClock: %v", err)
	}
	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-a",
		PartitionID: "part-1",
		StateHash:   "hash-alpha",
		Epoch:       4,
		Clock:       equalClock,
	}); err != nil {
		t.Fatalf("record alpha: %v", err)
	}
	if err := detector.RecordPartitionState(&PartitionState{
		ClusterID:   "cluster-b",
		PartitionID: "part-2",
		StateHash:   "hash-beta",
		Epoch:       4,
		Clock:       equalClock.Clone(),
	}); err != nil {
		t.Fatalf("record beta: %v", err)
	}

	eqReport := detector.DetectForks()
	if !eqReport.Detected || len(eqReport.Divergences) != 1 {
		t.Fatalf("expected 1 equivocation divergence, got detected=%v count=%d", eqReport.Detected, len(eqReport.Divergences))
	}
	if eqReport.Divergences[0].Relation != CausalEqual {
		t.Fatalf("expected CausalEqual equivocation, got %s", eqReport.Divergences[0].Relation)
	}
}

func TestForkDetector_DefensiveCloningAndNegativeBoundaries(t *testing.T) {
	var nilDetector *ForkDetector
	if err := nilDetector.RecordPartitionState(&PartitionState{}); err == nil {
		t.Fatalf("expected error on nil ForkDetector")
	}
	if nilDetector.SnapshotPartitions() != nil {
		t.Fatalf("expected nil snapshot on nil ForkDetector")
	}
	nilDetector.Reset()

	var nilState *PartitionState
	if nilState.Clone() != nil {
		t.Fatalf("expected nil Clone for nil PartitionState")
	}

	detector := NewForkDetector()
	invalidCases := []*PartitionState{
		nil,
		{PartitionID: "p1", StateHash: "h1", Clock: NewVectorClock()},
		{ClusterID: "c1", StateHash: "h1", Clock: NewVectorClock()},
		{ClusterID: "c1", PartitionID: "p1", Clock: NewVectorClock()},
		{ClusterID: "c1", PartitionID: "p1", StateHash: "h1", Epoch: -1, Clock: NewVectorClock()},
		{ClusterID: "c1", PartitionID: "p1", StateHash: "h1", Clock: nil},
	}
	for i, tc := range invalidCases {
		if err := detector.RecordPartitionState(tc); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}

	origClock := NewVectorClock()
	if err := origClock.Tick("n1"); err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	origPayload := []byte("original-payload")
	state := &PartitionState{
		ClusterID:   "cluster-1",
		PartitionID: "part-1",
		StateHash:   "hash-1",
		Epoch:       1,
		Clock:       origClock,
		Payload:     origPayload,
	}
	if err := detector.RecordPartitionState(state); err != nil {
		t.Fatalf("RecordPartitionState failed: %v", err)
	}

	if err := origClock.Tick("n1"); err != nil {
		t.Fatalf("Tick failed: %v", err)
	}
	origPayload[0] = 'X'

	snap := detector.SnapshotPartitions()
	if len(snap) != 1 {
		t.Fatalf("expected 1 partition, got %d", len(snap))
	}
	if snap[0].Clock.Get("n1") != 1 {
		t.Fatalf("external clock mutation leaked into ForkDetector")
	}
	if string(snap[0].Payload) != "original-payload" {
		t.Fatalf("external payload mutation leaked into ForkDetector")
	}
	snap[0].Payload[0] = 'Y'
	snapAgain := detector.SnapshotPartitions()
	if string(snapAgain[0].Payload) != "original-payload" {
		t.Fatalf("snapshot payload mutation leaked into ForkDetector")
	}
}

func TestForkDetector_ConcurrentStress(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	detector := NewForkDetector()
	const workers = 8
	const iterations = 25

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterations)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		workerID := w
		goroutinelabels.NewGoroutine("consensus_fork_detector_stress", "concurrent fork detector stress").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if err := ctx.Err(); err != nil {
					errCh <- err
					return
				}
				clk := NewVectorClock()
				nodeName := fmt.Sprintf("node-%d", workerID)
				for step := 0; step <= i; step++ {
					if err := clk.Tick(nodeName); err != nil {
						errCh <- err
						return
					}
				}
				err := detector.RecordPartitionState(&PartitionState{
					ClusterID:   fmt.Sprintf("cluster-%d", workerID),
					PartitionID: fmt.Sprintf("part-%d", workerID),
					StateHash:   fmt.Sprintf("hash-%d-%d", workerID, i),
					Epoch:       int64(i + 1),
					Clock:       clk,
					Payload:     []byte(fmt.Sprintf("payload-%d-%d", workerID, i)),
				})
				if err != nil {
					errCh <- err
					return
				}
				scan := detector.DetectForks()
				if scan.DetectedAt.IsZero() {
					errCh <- errors.New("expected non-zero DetectedAt")
					return
				}
			}
		})
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}

	report := detector.DetectForks()
	if !report.Detected {
		t.Fatalf("expected concurrent forks across independent worker clusters")
	}
}

func TestForkDetector_ASTAudit(t *testing.T) {
	auditor := qa.NewASTAuditor()
	targetFiles := []string{"vector_clock.go", "fork_detector.go", "fork_detector_test.go"}

	for _, file := range targetFiles {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("failed to audit %s: %v", file, err)
		}
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}
