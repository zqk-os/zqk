package consensus

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	// ErrEmptyNodeID is returned when a vector clock operation receives an empty node identifier.
	ErrEmptyNodeID = errors.New("vector clock node ID cannot be empty")
	// ErrClockOverflow is returned when ticking a vector clock counter would overflow uint64.
	ErrClockOverflow = errors.New("vector clock counter overflow")
)

// CausalRelation describes the partial-order relationship between two vector clocks.
type CausalRelation int

const (
	// CausalEqual indicates both vector clocks have identical logical timestamps for all nodes.
	CausalEqual CausalRelation = iota
	// CausalBefore indicates the receiver causally happened strictly before the other clock.
	CausalBefore
	// CausalAfter indicates the receiver causally happened strictly after the other clock.
	CausalAfter
	// CausalConcurrent indicates neither clock dominates the other (a causal fork).
	CausalConcurrent
)

// String returns the canonical string representation of a CausalRelation.
func (r CausalRelation) String() string {
	switch r {
	case CausalEqual:
		return "equal"
	case CausalBefore:
		return "before"
	case CausalAfter:
		return "after"
	case CausalConcurrent:
		return "concurrent"
	default:
		return "unknown"
	}
}

// VectorClock tracks logical causality across distributed swarm cluster nodes.
type VectorClock struct {
	clocks map[string]uint64
}

// NewVectorClock creates an empty VectorClock.
func NewVectorClock() *VectorClock {
	return &VectorClock{
		clocks: make(map[string]uint64),
	}
}

// NewVectorClockFromMap creates a VectorClock initialized with a defensive copy of entries.
func NewVectorClockFromMap(entries map[string]uint64) (*VectorClock, error) {
	vc := NewVectorClock()
	for nodeID, val := range entries {
		if strings.TrimSpace(nodeID) == "" {
			return nil, ErrEmptyNodeID
		}
		vc.clocks[nodeID] = val
	}
	return vc, nil
}

// Clone returns a deep defensive copy of the VectorClock.
func (vc *VectorClock) Clone() *VectorClock {
	if vc == nil {
		return nil
	}
	cloned := make(map[string]uint64, len(vc.clocks))
	for k, v := range vc.clocks {
		cloned[k] = v
	}
	return &VectorClock{clocks: cloned}
}

// Snapshot returns a defensive map copy of the clock's entries.
func (vc *VectorClock) Snapshot() map[string]uint64 {
	if vc == nil {
		return make(map[string]uint64)
	}
	snap := make(map[string]uint64, len(vc.clocks))
	for k, v := range vc.clocks {
		snap[k] = v
	}
	return snap
}

// Get returns the logical clock value for nodeID, or 0 if not present.
func (vc *VectorClock) Get(nodeID string) uint64 {
	if vc == nil || vc.clocks == nil {
		return 0
	}
	return vc.clocks[nodeID]
}

// Tick increments the logical clock counter for nodeID by 1.
func (vc *VectorClock) Tick(nodeID string) error {
	if vc == nil {
		return errors.New("vector clock cannot be nil")
	}
	if strings.TrimSpace(nodeID) == "" {
		return ErrEmptyNodeID
	}
	if vc.clocks == nil {
		vc.clocks = make(map[string]uint64)
	}
	if vc.clocks[nodeID] == math.MaxUint64 {
		return fmt.Errorf("%w: node %q", ErrClockOverflow, nodeID)
	}
	vc.clocks[nodeID]++
	return nil
}

// Merge updates vc in-place to the pointwise maximum of vc and other.
func (vc *VectorClock) Merge(other *VectorClock) {
	if vc == nil || other == nil || len(other.clocks) == 0 {
		return
	}
	if vc.clocks == nil {
		vc.clocks = make(map[string]uint64, len(other.clocks))
	}
	for nodeID, otherVal := range other.clocks {
		if otherVal > vc.clocks[nodeID] {
			vc.clocks[nodeID] = otherVal
		}
	}
}

// Compare determines the partial-order causal relationship between vc and other.
func (vc *VectorClock) Compare(other *VectorClock) CausalRelation {
	var less, greater bool

	if vc != nil {
		for nodeID, leftVal := range vc.clocks {
			rightVal := other.Get(nodeID)
			if leftVal < rightVal {
				less = true
			} else if leftVal > rightVal {
				greater = true
			}
		}
	}

	if other != nil {
		for nodeID, rightVal := range other.clocks {
			leftVal := vc.Get(nodeID)
			if leftVal < rightVal {
				less = true
			} else if leftVal > rightVal {
				greater = true
			}
		}
	}

	switch {
	case less && greater:
		return CausalConcurrent
	case less:
		return CausalBefore
	case greater:
		return CausalAfter
	default:
		return CausalEqual
	}
}

// Sum returns the saturating sum of all logical clock counters.
func (vc *VectorClock) Sum() uint64 {
	if vc == nil {
		return 0
	}
	var total uint64
	for _, v := range vc.clocks {
		if v > math.MaxUint64-total {
			return math.MaxUint64
		}
		total += v
	}
	return total
}

// Validate verifies the vector clock is non-nil and contains no empty node IDs.
func (vc *VectorClock) Validate() error {
	if vc == nil {
		return errors.New("vector clock cannot be nil")
	}
	for nodeID := range vc.clocks {
		if strings.TrimSpace(nodeID) == "" {
			return ErrEmptyNodeID
		}
	}
	return nil
}

// VectorClockFromRequiredMap builds a vector clock from entries and rejects a nil map.
func VectorClockFromRequiredMap(entries map[string]uint64) (*VectorClock, error) {
	if entries == nil {
		return nil, errors.New("vector clock is required")
	}
	vc, err := NewVectorClockFromMap(entries)
	if err != nil {
		return nil, fmt.Errorf("invalid vector clock: %w", err)
	}
	return vc, nil
}
