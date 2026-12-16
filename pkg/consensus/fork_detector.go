package consensus

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// PartitionState captures the observed consensus state and vector clock of a cluster partition.
type PartitionState struct {
	ClusterID   string       `json:"cluster_id"`
	PartitionID string       `json:"partition_id"`
	StateHash   string       `json:"state_hash"`
	Epoch       int64        `json:"epoch"`
	Clock       *VectorClock `json:"clock"`
	ObservedAt  time.Time    `json:"observed_at"`
	Payload     []byte       `json:"payload,omitempty"`
}

// Validate enforces fail-closed invariants on a PartitionState.
func (p *PartitionState) Validate() error {
	if p == nil {
		return errors.New("partition state cannot be nil")
	}
	if err := strutil.ErrorOnBlank(p.ClusterID, "cluster_id cannot be empty"); err != nil {
		return err
	}
	if err := strutil.ErrorOnBlank(p.PartitionID, "partition_id cannot be empty"); err != nil {
		return err
	}
	if strings.TrimSpace(p.StateHash) == "" {
		return ErrEmptyHash
	}
	if p.Epoch < 0 {
		return ErrInvalidIndex
	}
	if err := p.Clock.Validate(); err != nil {
		return fmt.Errorf("invalid partition vector clock: %w", err)
	}
	return nil
}

// Clone returns a deep defensive copy of the PartitionState.
func (p *PartitionState) Clone() *PartitionState {
	if p == nil {
		return nil
	}
	var payloadCopy []byte
	if p.Payload != nil {
		payloadCopy = make([]byte, len(p.Payload))
		copy(payloadCopy, p.Payload)
	}
	return &PartitionState{
		ClusterID:   p.ClusterID,
		PartitionID: p.PartitionID,
		StateHash:   p.StateHash,
		Epoch:       p.Epoch,
		Clock:       p.Clock.Clone(),
		ObservedAt:  p.ObservedAt,
		Payload:     payloadCopy,
	}
}

// DivergencePair records two partitions whose causal histories or state hashes conflict.
type DivergencePair struct {
	Left     *PartitionState `json:"left"`
	Right    *PartitionState `json:"right"`
	Relation CausalRelation  `json:"relation"`
	Reason   string          `json:"reason"`
}

// ForkReport summarizes the result of a multi-cluster fork detection scan.
type ForkReport struct {
	Detected    bool              `json:"detected"`
	DetectedAt  time.Time         `json:"detected_at"`
	Partitions  []*PartitionState `json:"partitions"`
	Divergences []DivergencePair  `json:"divergences"`
}

// ForkDetector tracks partition states across swarm clusters and detects causal forks or equivocation.
type ForkDetector struct {
	mu         sync.RWMutex
	partitions map[string]*PartitionState
}

// NewForkDetector constructs an initialized, thread-safe ForkDetector.
func NewForkDetector() *ForkDetector {
	return &ForkDetector{
		partitions: make(map[string]*PartitionState),
	}
}

func partitionMapKey(clusterID, partitionID string) string {
	return clusterID + "\x00" + partitionID
}

// RecordPartitionState validates and stores a defensive copy of a partition's observed state.
func (d *ForkDetector) RecordPartitionState(state *PartitionState) error {
	if d == nil {
		return errors.New("fork detector cannot be nil")
	}
	if err := state.Validate(); err != nil {
		return err
	}

	cloned := state.Clone()
	if cloned.ObservedAt.IsZero() {
		cloned.ObservedAt = time.Now().UTC()
	}

	key := partitionMapKey(cloned.ClusterID, cloned.PartitionID)

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.partitions == nil {
		d.partitions = make(map[string]*PartitionState)
	}
	d.partitions[key] = cloned
	return nil
}

// SnapshotPartitions returns a deterministically sorted slice of cloned partition states.
func (d *ForkDetector) SnapshotPartitions() []*PartitionState {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	result := make([]*PartitionState, 0, len(d.partitions))
	for _, p := range d.partitions {
		result = append(result, p.Clone())
	}
	d.mu.RUnlock()

	sort.Slice(result, func(i, j int) bool {
		if result[i].ClusterID != result[j].ClusterID {
			return result[i].ClusterID < result[j].ClusterID
		}
		return result[i].PartitionID < result[j].PartitionID
	})
	return result
}

// DetectForks scans all recorded partitions for concurrent causal histories or same-clock equivocation.
func (d *ForkDetector) DetectForks() ForkReport {
	partitions := d.SnapshotPartitions()
	report := ForkReport{
		DetectedAt:  time.Now().UTC(),
		Partitions:  partitions,
		Divergences: make([]DivergencePair, 0),
	}

	for i := 0; i < len(partitions); i++ {
		for j := i + 1; j < len(partitions); j++ {
			left := partitions[i]
			right := partitions[j]
			rel := left.Clock.Compare(right.Clock)

			switch {
			case rel == CausalConcurrent:
				report.Detected = true
				report.Divergences = append(report.Divergences, DivergencePair{
					Left:     left.Clone(),
					Right:    right.Clone(),
					Relation: rel,
					Reason:   fmt.Sprintf("%s: concurrent causal histories between %q and %q", ErrForkDetected, left.PartitionID, right.PartitionID),
				})
			case rel == CausalEqual && left.StateHash != right.StateHash:
				report.Detected = true
				report.Divergences = append(report.Divergences, DivergencePair{
					Left:     left.Clone(),
					Right:    right.Clone(),
					Relation: rel,
					Reason:   fmt.Sprintf("%s: same-clock equivocation between %q (%q) and %q (%q)", ErrForkDetected, left.PartitionID, left.StateHash, right.PartitionID, right.StateHash),
				})
			}
		}
	}

	return report
}

// Reset clears all recorded partition observations from the detector.
func (d *ForkDetector) Reset() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.partitions = make(map[string]*PartitionState)
}
