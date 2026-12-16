package consensus

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

var (
	// ErrInvalidClusterTopology is returned when a reconciler is configured with fewer than 1 node.
	ErrInvalidClusterTopology = errors.New("cluster topology must contain at least 1 node")
	// ErrVoterEquivocation is returned when a voter signs conflicting state hashes in the same arbitration round.
	ErrVoterEquivocation = errors.New("voter equivocation detected across conflicting state hashes")
)

// ForkProposal represents a candidate state submitted by a cluster partition during split-brain arbitration.
type ForkProposal struct {
	ClusterID string       `json:"cluster_id"`
	StateHash string       `json:"state_hash"`
	Epoch     int64        `json:"epoch"`
	Clock     *VectorClock `json:"clock"`
	Payload   []byte       `json:"payload,omitempty"`
	Voters    []string     `json:"voters"`
}

// Validate enforces fail-closed structural invariants on a ForkProposal.
func (p *ForkProposal) Validate() error {
	if p == nil {
		return errors.New("fork proposal cannot be nil")
	}
	if err := strutil.ErrorOnBlank(p.ClusterID, "fork proposal cluster_id cannot be empty"); err != nil {
		return err
	}
	if strings.TrimSpace(p.StateHash) == "" {
		return ErrEmptyHash
	}
	if p.Epoch < 0 {
		return ErrInvalidIndex
	}
	if err := p.Clock.Validate(); err != nil {
		return fmt.Errorf("invalid fork proposal vector clock: %w", err)
	}
	if len(p.Voters) == 0 {
		return errors.New("fork proposal must include at least one voter")
	}
	for _, voter := range p.Voters {
		if err := strutil.ErrorOnBlank(voter, "fork proposal voter ID cannot be empty"); err != nil {
			return err
		}
	}
	return nil
}

// Clone returns a deep defensive copy of the ForkProposal.
func (p *ForkProposal) Clone() *ForkProposal {
	if p == nil {
		return nil
	}
	var payloadCopy []byte
	if p.Payload != nil {
		payloadCopy = make([]byte, len(p.Payload))
		copy(payloadCopy, p.Payload)
	}
	var votersCopy []string
	if p.Voters != nil {
		votersCopy = make([]string, len(p.Voters))
		copy(votersCopy, p.Voters)
	}
	return &ForkProposal{
		ClusterID: p.ClusterID,
		StateHash: p.StateHash,
		Epoch:     p.Epoch,
		Clock:     p.Clock.Clone(),
		Payload:   payloadCopy,
		Voters:    votersCopy,
	}
}

// ReconciliationResult records the outcome of quorum-arbitrated split-brain reconciliation.
type ReconciliationResult struct {
	Winner                *ForkProposal   `json:"winner"`
	WinningVotes          int             `json:"winning_votes"`
	QuorumThreshold       int             `json:"quorum_threshold"`
	TotalNodes            int             `json:"total_nodes"`
	HealedClock           *VectorClock    `json:"healed_clock"`
	Discarded             []*ForkProposal `json:"discarded"`
	ArbitratedAt          time.Time       `json:"arbitrated_at"`
	DeterministicTieBreak string          `json:"deterministic_tie_break"`
}

// SplitBrainReconciler arbitrates divergent fork proposals using strict majority quorum and deterministic tie-breaking.
type SplitBrainReconciler struct {
	totalNodes int
}

// NewSplitBrainReconciler creates a SplitBrainReconciler for a cluster of totalNodes peers.
func NewSplitBrainReconciler(totalNodes int) (*SplitBrainReconciler, error) {
	if totalNodes < 1 {
		return nil, fmt.Errorf("%w: got %d", ErrInvalidClusterTopology, totalNodes)
	}
	return &SplitBrainReconciler{totalNodes: totalNodes}, nil
}

// TotalNodes returns the configured total node count for quorum calculation.
func (r *SplitBrainReconciler) TotalNodes() int {
	if r == nil {
		return 0
	}
	return r.totalNodes
}

// QuorumThreshold returns the strict majority threshold (totalNodes/2 + 1).
func (r *SplitBrainReconciler) QuorumThreshold() int {
	if r == nil || r.totalNodes < 1 {
		return 0
	}
	return (r.totalNodes / 2) + 1
}

type aggregatedCandidate struct {
	proposal *ForkProposal
	voters   map[string]struct{}
}

// ArbitrateFork validates proposals, enforces equivocation and quorum rules, and selects a deterministic winner.
func (r *SplitBrainReconciler) ArbitrateFork(ctx context.Context, proposals []*ForkProposal) (*ReconciliationResult, error) {
	if r == nil || r.totalNodes < 1 {
		return nil, ErrInvalidClusterTopology
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if len(proposals) == 0 {
		return nil, errors.New("at least one fork proposal is required")
	}

	candidates, healedClock, err := aggregateForkProposals(proposals)
	if err != nil {
		return nil, err
	}

	threshold := r.QuorumThreshold()
	eligible := make([]*aggregatedCandidate, 0, len(candidates))
	for _, cand := range candidates {
		if len(cand.voters) >= threshold {
			eligible = append(eligible, cand)
		}
	}

	if len(eligible) == 0 {
		return nil, fmt.Errorf("%w: no candidate met quorum threshold %d of %d", ErrQuorumShortfall, threshold, r.totalNodes)
	}

	sortCandidatesDeterministic(eligible)
	winnerCand := eligible[0]
	tieBreak := describeTieBreak(eligible)

	winner := finalizeCandidateProposal(winnerCand)
	discarded := collectDiscardedProposals(proposals, winner.StateHash)

	return &ReconciliationResult{
		Winner:                winner,
		WinningVotes:          len(winnerCand.voters),
		QuorumThreshold:       threshold,
		TotalNodes:            r.totalNodes,
		HealedClock:           healedClock,
		Discarded:             discarded,
		ArbitratedAt:          time.Now().UTC(),
		DeterministicTieBreak: tieBreak,
	}, nil
}

func aggregateForkProposals(proposals []*ForkProposal) (map[string]*aggregatedCandidate, *VectorClock, error) {
	voterHash := make(map[string]string)
	candidates := make(map[string]*aggregatedCandidate)
	healedClock := NewVectorClock()

	for _, prop := range proposals {
		if err := prop.Validate(); err != nil {
			return nil, nil, err
		}
		healedClock.Merge(prop.Clock)

		cand, exists := candidates[prop.StateHash]
		if !exists {
			cand = &aggregatedCandidate{
				proposal: prop.Clone(),
				voters:   make(map[string]struct{}, len(prop.Voters)),
			}
			candidates[prop.StateHash] = cand
		} else {
			cand.proposal.Clock.Merge(prop.Clock)
			if prop.Epoch > cand.proposal.Epoch ||
				(prop.Epoch == cand.proposal.Epoch && prop.ClusterID < cand.proposal.ClusterID) {
				mergedClock := cand.proposal.Clock.Clone()
				cand.proposal = prop.Clone()
				cand.proposal.Clock = mergedClock
			}
		}

		for _, voter := range prop.Voters {
			if prevHash, voted := voterHash[voter]; voted && prevHash != prop.StateHash {
				return nil, nil, fmt.Errorf("%w: voter %q signed %q and %q", ErrVoterEquivocation, voter, prevHash, prop.StateHash)
			}
			voterHash[voter] = prop.StateHash
			cand.voters[voter] = struct{}{}
		}
	}

	return candidates, healedClock, nil
}

func sortCandidatesDeterministic(eligible []*aggregatedCandidate) {
	sort.Slice(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if len(a.voters) != len(b.voters) {
			return len(a.voters) > len(b.voters)
		}
		if a.proposal.Epoch != b.proposal.Epoch {
			return a.proposal.Epoch > b.proposal.Epoch
		}
		sumA, sumB := a.proposal.Clock.Sum(), b.proposal.Clock.Sum()
		if sumA != sumB {
			return sumA > sumB
		}
		return a.proposal.StateHash < b.proposal.StateHash
	})
}

func describeTieBreak(sortedEligible []*aggregatedCandidate) string {
	if len(sortedEligible) <= 1 {
		return "uncontested"
	}
	first, second := sortedEligible[0], sortedEligible[1]
	if len(first.voters) != len(second.voters) {
		return "votes"
	}
	if first.proposal.Epoch != second.proposal.Epoch {
		return "epoch"
	}
	if first.proposal.Clock.Sum() != second.proposal.Clock.Sum() {
		return "clock_sum"
	}
	return "state_hash"
}

func finalizeCandidateProposal(cand *aggregatedCandidate) *ForkProposal {
	winner := cand.proposal.Clone()
	voters := make([]string, 0, len(cand.voters))
	for voter := range cand.voters {
		voters = append(voters, voter)
	}
	sort.Strings(voters)
	winner.Voters = voters
	return winner
}

func collectDiscardedProposals(proposals []*ForkProposal, winningHash string) []*ForkProposal {
	discarded := make([]*ForkProposal, 0)
	for _, prop := range proposals {
		if prop.StateHash != winningHash {
			discarded = append(discarded, prop.Clone())
		}
	}
	sort.Slice(discarded, func(i, j int) bool {
		if discarded[i].StateHash != discarded[j].StateHash {
			return discarded[i].StateHash < discarded[j].StateHash
		}
		return discarded[i].ClusterID < discarded[j].ClusterID
	})
	return discarded
}
