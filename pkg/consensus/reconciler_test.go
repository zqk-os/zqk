package consensus

import (
	"context"
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func mustClock(t *testing.T, entries map[string]uint64) *VectorClock {
	t.Helper()
	clk, err := NewVectorClockFromMap(entries)
	if err != nil {
		t.Fatalf("NewVectorClockFromMap: %v", err)
	}
	return clk
}

func TestSplitBrainReconciler_MajorityQuorumAndHealedClock(t *testing.T) {
	reconciler, err := NewSplitBrainReconciler(5)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}
	if reconciler.TotalNodes() != 5 || reconciler.QuorumThreshold() != 3 {
		t.Fatalf("unexpected topology: total=%d threshold=%d", reconciler.TotalNodes(), reconciler.QuorumThreshold())
	}

	clockA := mustClock(t, map[string]uint64{"n1": 3, "n2": 2})
	clockB := mustClock(t, map[string]uint64{"n1": 1, "n3": 5})

	proposals := []*ForkProposal{
		{
			ClusterID: "cluster-a",
			StateHash: "hash-majority",
			Epoch:     4,
			Clock:     clockA,
			Payload:   []byte("majority-state"),
			Voters:    []string{"v1", "v2", "v3"},
		},
		{
			ClusterID: "cluster-b",
			StateHash: "hash-minority",
			Epoch:     6,
			Clock:     clockB,
			Payload:   []byte("minority-state"),
			Voters:    []string{"v4", "v5"},
		},
	}

	res, err := reconciler.ArbitrateFork(context.Background(), proposals)
	if err != nil {
		t.Fatalf("ArbitrateFork failed: %v", err)
	}
	if res.Winner.StateHash != "hash-majority" || res.WinningVotes != 3 {
		t.Fatalf("unexpected winner: %+v votes=%d", res.Winner, res.WinningVotes)
	}
	if res.DeterministicTieBreak != "uncontested" {
		t.Fatalf("expected uncontested tie-break, got %q", res.DeterministicTieBreak)
	}
	if len(res.Discarded) != 1 || res.Discarded[0].StateHash != "hash-minority" {
		t.Fatalf("expected 1 discarded minority proposal, got %+v", res.Discarded)
	}
	if res.HealedClock.Compare(clockA) != CausalAfter || res.HealedClock.Compare(clockB) != CausalAfter {
		t.Fatalf("expected HealedClock %v to dominate all partition clocks", res.HealedClock.Snapshot())
	}
	if res.HealedClock.Get("n1") != 3 || res.HealedClock.Get("n2") != 2 || res.HealedClock.Get("n3") != 5 {
		t.Fatalf("unexpected HealedClock entries: %v", res.HealedClock.Snapshot())
	}
}

func TestSplitBrainReconciler_DeterministicTieBreaking(t *testing.T) {
	reconciler, err := NewSplitBrainReconciler(2)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}

	// Threshold for 2 nodes is 2; test multi-candidate tie-breaks using 1-node threshold (1)
	// so two independent candidates can both satisfy quorum.
	singleThreshold, err := NewSplitBrainReconciler(1)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler(1): %v", err)
	}

	t.Run("HighestVotesWins", func(t *testing.T) {
		res, err := singleThreshold.ArbitrateFork(context.Background(), []*ForkProposal{
			{ClusterID: "c1", StateHash: "hash-a", Epoch: 10, Clock: mustClock(t, map[string]uint64{"n1": 9}), Voters: []string{"v1"}},
			{ClusterID: "c2", StateHash: "hash-b", Epoch: 1, Clock: mustClock(t, map[string]uint64{"n2": 1}), Voters: []string{"v2", "v3"}},
		})
		if err != nil {
			t.Fatalf("ArbitrateFork: %v", err)
		}
		if res.Winner.StateHash != "hash-b" || res.DeterministicTieBreak != "votes" {
			t.Fatalf("expected hash-b by votes, got %q (%q)", res.Winner.StateHash, res.DeterministicTieBreak)
		}
	})

	t.Run("HighestEpochWins", func(t *testing.T) {
		res, err := singleThreshold.ArbitrateFork(context.Background(), []*ForkProposal{
			{ClusterID: "c1", StateHash: "hash-a", Epoch: 2, Clock: mustClock(t, map[string]uint64{"n1": 9}), Voters: []string{"v1"}},
			{ClusterID: "c2", StateHash: "hash-b", Epoch: 5, Clock: mustClock(t, map[string]uint64{"n2": 1}), Voters: []string{"v2"}},
		})
		if err != nil {
			t.Fatalf("ArbitrateFork: %v", err)
		}
		if res.Winner.StateHash != "hash-b" || res.DeterministicTieBreak != "epoch" {
			t.Fatalf("expected hash-b by epoch, got %q (%q)", res.Winner.StateHash, res.DeterministicTieBreak)
		}
	})

	t.Run("HighestClockSumWins", func(t *testing.T) {
		res, err := singleThreshold.ArbitrateFork(context.Background(), []*ForkProposal{
			{ClusterID: "c1", StateHash: "hash-a", Epoch: 5, Clock: mustClock(t, map[string]uint64{"n1": 2}), Voters: []string{"v1"}},
			{ClusterID: "c2", StateHash: "hash-b", Epoch: 5, Clock: mustClock(t, map[string]uint64{"n2": 7}), Voters: []string{"v2"}},
		})
		if err != nil {
			t.Fatalf("ArbitrateFork: %v", err)
		}
		if res.Winner.StateHash != "hash-b" || res.DeterministicTieBreak != "clock_sum" {
			t.Fatalf("expected hash-b by clock_sum, got %q (%q)", res.Winner.StateHash, res.DeterministicTieBreak)
		}
	})

	t.Run("LexicographicallySmallestHashWins", func(t *testing.T) {
		res, err := singleThreshold.ArbitrateFork(context.Background(), []*ForkProposal{
			{ClusterID: "c2", StateHash: "hash-zeta", Epoch: 5, Clock: mustClock(t, map[string]uint64{"n2": 4}), Voters: []string{"v2"}},
			{ClusterID: "c1", StateHash: "hash-alpha", Epoch: 5, Clock: mustClock(t, map[string]uint64{"n1": 4}), Voters: []string{"v1"}},
		})
		if err != nil {
			t.Fatalf("ArbitrateFork: %v", err)
		}
		if res.Winner.StateHash != "hash-alpha" || res.DeterministicTieBreak != "state_hash" {
			t.Fatalf("expected hash-alpha by state_hash, got %q (%q)", res.Winner.StateHash, res.DeterministicTieBreak)
		}
	})

	if reconciler.QuorumThreshold() != 2 {
		t.Fatalf("expected quorum threshold 2 for 2 nodes")
	}
}

func TestSplitBrainReconciler_DeduplicationEquivocationAndSubQuorum(t *testing.T) {
	reconciler, err := NewSplitBrainReconciler(5)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}

	// Duplicate votes for the same hash do not inflate vote count past quorum (only 2 unique voters < 3).
	_, err = reconciler.ArbitrateFork(context.Background(), []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-x",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n1": 1}),
			Voters:    []string{"v1", "v1", "v2"},
		},
	})
	if !errors.Is(err, ErrQuorumShortfall) {
		t.Fatalf("expected ErrQuorumShortfall after voter deduplication, got %v", err)
	}

	// Distinct clusters submitting the same StateHash aggregate unique voters to reach quorum.
	res, err := reconciler.ArbitrateFork(context.Background(), []*ForkProposal{
		{
			ClusterID: "c2",
			StateHash: "hash-x",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n1": 1}),
			Voters:    []string{"v1", "v2"},
		},
		{
			ClusterID: "c1",
			StateHash: "hash-x",
			Epoch:     3,
			Clock:     mustClock(t, map[string]uint64{"n2": 2}),
			Voters:    []string{"v2", "v3"},
		},
	})
	if err != nil {
		t.Fatalf("expected aggregated unique voters to reach quorum, got %v", err)
	}
	if res.WinningVotes != 3 || res.Winner.Epoch != 3 {
		t.Fatalf("unexpected aggregated winner: votes=%d epoch=%d", res.WinningVotes, res.Winner.Epoch)
	}

	// Voter equivocation across different StateHash values must fail closed.
	_, err = reconciler.ArbitrateFork(context.Background(), []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-one",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n1": 2}),
			Voters:    []string{"v1", "v2", "v3"},
		},
		{
			ClusterID: "c2",
			StateHash: "hash-two",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n2": 2}),
			Voters:    []string{"v3", "v4"},
		},
	})
	if !errors.Is(err, ErrVoterEquivocation) {
		t.Fatalf("expected ErrVoterEquivocation, got %v", err)
	}
}

func TestSplitBrainReconciler_NegativeBoundariesAndContextCancel(t *testing.T) {
	if _, err := NewSplitBrainReconciler(0); !errors.Is(err, ErrInvalidClusterTopology) {
		t.Fatalf("expected ErrInvalidClusterTopology for 0 nodes, got %v", err)
	}

	var nilRec *SplitBrainReconciler
	if nilRec.TotalNodes() != 0 || nilRec.QuorumThreshold() != 0 {
		t.Fatalf("expected zero topology for nil reconciler")
	}
	if _, err := nilRec.ArbitrateFork(context.Background(), nil); !errors.Is(err, ErrInvalidClusterTopology) {
		t.Fatalf("expected ErrInvalidClusterTopology for nil reconciler, got %v", err)
	}

	var nilProp *ForkProposal
	if nilProp.Clone() != nil {
		t.Fatalf("expected nil Clone for nil ForkProposal")
	}

	reconciler, err := NewSplitBrainReconciler(3)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := reconciler.ArbitrateFork(canceledCtx, []*ForkProposal{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if _, err := reconciler.ArbitrateFork(context.Background(), nil); err == nil {
		t.Fatalf("expected error on empty proposals slice")
	}

	invalidProposals := []*ForkProposal{
		nil,
		{StateHash: "h1", Clock: NewVectorClock(), Voters: []string{"v1"}},
		{ClusterID: "c1", Clock: NewVectorClock(), Voters: []string{"v1"}},
		{ClusterID: "c1", StateHash: "h1", Epoch: -1, Clock: NewVectorClock(), Voters: []string{"v1"}},
		{ClusterID: "c1", StateHash: "h1", Clock: nil, Voters: []string{"v1"}},
		{ClusterID: "c1", StateHash: "h1", Clock: NewVectorClock(), Voters: nil},
		{ClusterID: "c1", StateHash: "h1", Clock: NewVectorClock(), Voters: []string{" "}},
	}
	for i, bad := range invalidProposals {
		if _, err := reconciler.ArbitrateFork(context.Background(), []*ForkProposal{bad}); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
}

func TestSplitBrainReconciler_ASTAudit(t *testing.T) {
	auditor := qa.NewASTAuditor()
	targetFiles := []string{"reconciler.go", "reconciler_test.go"}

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
