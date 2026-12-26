package consensus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
)

var (
	// ErrRollbackRequired is returned when applying a reconciled state fails and rollback is triggered.
	ErrRollbackRequired = errors.New("state apply failed; rollback required")
	// ErrRollbackFailed is returned when restoring the pre-reconciliation checkpoint also fails.
	ErrRollbackFailed = errors.New("state rollback restoration failed")
)

// ReconciliationTelemetrySnapshot is an immutable point-in-time view of reconciliation counters.
type ReconciliationTelemetrySnapshot struct {
	ForksDetected            int64     `json:"forks_detected"`
	ReconciliationsAttempted int64     `json:"reconciliations_attempted"`
	ReconciliationsSucceeded int64     `json:"reconciliations_succeeded"`
	SubQuorumRejections      int64     `json:"sub_quorum_rejections"`
	EquivocationRejections   int64     `json:"equivocation_rejections"`
	RollbacksExecuted        int64     `json:"rollbacks_executed"`
	RollbackFailures         int64     `json:"rollback_failures"`
	LastHealedAt             time.Time `json:"last_healed_at"`
	LastRejectionReason      string    `json:"last_rejection_reason"`
}

// ReconciliationTelemetry tracks thread-safe operational metrics for split-brain reconciliation.
type ReconciliationTelemetry struct {
	mu   sync.RWMutex
	snap ReconciliationTelemetrySnapshot
}

// NewReconciliationTelemetry constructs an empty ReconciliationTelemetry collector.
func NewReconciliationTelemetry() *ReconciliationTelemetry {
	return &ReconciliationTelemetry{}
}

func (t *ReconciliationTelemetry) mutate(fn func(*ReconciliationTelemetrySnapshot)) {
	if t == nil {
		return
	}
	concurrency.DoLocked(&t.mu, func() {
		fn(&t.snap)
	})
}

// RecordForkDetected increments the detected forks counter.
func (t *ReconciliationTelemetry) RecordForkDetected() {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) { s.ForksDetected++ })
}

// RecordAttempt increments the attempted reconciliations counter.
func (t *ReconciliationTelemetry) RecordAttempt() {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) { s.ReconciliationsAttempted++ })
}

// RecordSuccess records a completed reconciliation and updates LastHealedAt.
func (t *ReconciliationTelemetry) RecordSuccess(healedAt time.Time) {
	if healedAt.IsZero() {
		healedAt = time.Now().UTC()
	}
	t.mutate(func(s *ReconciliationTelemetrySnapshot) {
		s.ReconciliationsSucceeded++
		s.LastHealedAt = healedAt
	})
}

// RecordSubQuorumRejection records a sub-quorum rejection event.
func (t *ReconciliationTelemetry) RecordSubQuorumRejection(reason string) {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) {
		s.SubQuorumRejections++
		s.LastRejectionReason = reason
	})
}

// RecordEquivocationRejection records a voter equivocation rejection event.
func (t *ReconciliationTelemetry) RecordEquivocationRejection(reason string) {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) {
		s.EquivocationRejections++
		s.LastRejectionReason = reason
	})
}

// RecordRollbackExecuted records a successful state rollback after an apply failure.
func (t *ReconciliationTelemetry) RecordRollbackExecuted(reason string) {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) {
		s.RollbacksExecuted++
		s.LastRejectionReason = reason
	})
}

// RecordRollbackFailure records a double-fault where checkpoint restoration failed.
func (t *ReconciliationTelemetry) RecordRollbackFailure(reason string) {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) {
		s.RollbackFailures++
		s.LastRejectionReason = reason
	})
}

// Snapshot returns a thread-safe copy of all telemetry counters.
func (t *ReconciliationTelemetry) Snapshot() ReconciliationTelemetrySnapshot {
	if t == nil {
		return ReconciliationTelemetrySnapshot{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.snap
}

// Reset zeroes all telemetry counters and timestamps.
func (t *ReconciliationTelemetry) Reset() {
	t.mutate(func(s *ReconciliationTelemetrySnapshot) { *s = ReconciliationTelemetrySnapshot{} })
}

// StateStore abstracts checkpointed state mutation and rollback restoration for cluster reconciliation.
type StateStore interface {
	Snapshot() ([]byte, error)
	Apply(stateHash string, payload []byte, healedClock *VectorClock) error
	Restore(snapshot []byte) error
}

type inMemorySnapshot struct {
	StateHash string            `json:"state_hash"`
	Payload   []byte            `json:"payload,omitempty"`
	Clock     map[string]uint64 `json:"clock,omitempty"`
}

// InMemoryStateStore provides a thread-safe reference StateStore implementation with JSON checkpoints.
type InMemoryStateStore struct {
	mu        sync.RWMutex
	stateHash string
	payload   []byte
	clock     *VectorClock
}

// NewInMemoryStateStore constructs an initialized InMemoryStateStore with defensive copies.
func NewInMemoryStateStore(initialHash string, initialPayload []byte, initialClock *VectorClock) *InMemoryStateStore {
	var payloadCopy []byte
	if initialPayload != nil {
		payloadCopy = make([]byte, len(initialPayload))
		copy(payloadCopy, initialPayload)
	}
	clk := NewVectorClock()
	if initialClock != nil {
		clk = initialClock.Clone()
	}
	return &InMemoryStateStore{
		stateHash: initialHash,
		payload:   payloadCopy,
		clock:     clk,
	}
}

// Snapshot serializes the current state into an opaque rollback checkpoint.
func (s *InMemoryStateStore) Snapshot() ([]byte, error) {
	if s == nil {
		return nil, errors.New("state store cannot be nil")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := inMemorySnapshot{
		StateHash: s.stateHash,
		Payload:   s.payload,
		Clock:     s.clock.Snapshot(),
	}
	return json.Marshal(snap)
}

// Apply atomically replaces the store's state hash, payload, and vector clock.
func (s *InMemoryStateStore) Apply(stateHash string, payload []byte, healedClock *VectorClock) error {
	if s == nil {
		return errors.New("state store cannot be nil")
	}
	if stateHash == "" {
		return ErrEmptyHash
	}
	if err := healedClock.Validate(); err != nil {
		return fmt.Errorf("invalid healed clock: %w", err)
	}

	var payloadCopy []byte
	if payload != nil {
		payloadCopy = make([]byte, len(payload))
		copy(payloadCopy, payload)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateHash = stateHash
	s.payload = payloadCopy
	s.clock = healedClock.Clone()
	return nil
}

// Restore rolls back the store's state byte-for-byte from a previously captured Snapshot.
func (s *InMemoryStateStore) Restore(snapshot []byte) error {
	if s == nil {
		return errors.New("state store cannot be nil")
	}
	if len(snapshot) == 0 {
		return errors.New("rollback snapshot cannot be empty")
	}

	var snap inMemorySnapshot
	if err := json.Unmarshal(snapshot, &snap); err != nil {
		return fmt.Errorf("decode rollback snapshot: %w", err)
	}
	clk, err := NewVectorClockFromMap(snap.Clock)
	if err != nil {
		return fmt.Errorf("restore vector clock: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateHash = snap.StateHash
	s.payload = snap.Payload
	s.clock = clk
	return nil
}

func (s *InMemoryStateStore) readLocked(fn func()) {
	if s == nil {
		return
	}
	concurrency.DoRLocked(&s.mu, func() {
		fn()
	})
}

// StateHash returns the current committed state hash.
func (s *InMemoryStateStore) StateHash() string {
	var hash string
	s.readLocked(func() { hash = s.stateHash })
	return hash
}

// Payload returns a defensive copy of the current committed payload.
func (s *InMemoryStateStore) Payload() []byte {
	var out []byte
	s.readLocked(func() {
		if s.payload != nil {
			out = make([]byte, len(s.payload))
			copy(out, s.payload)
		}
	})
	return out
}

// Clock returns a defensive clone of the current committed vector clock.
func (s *InMemoryStateStore) Clock() *VectorClock {
	var clk *VectorClock
	s.readLocked(func() { clk = s.clock.Clone() })
	return clk
}

// TransactionalReconciler coordinates fork detection, quorum arbitration, transactional apply/rollback, and telemetry.
type TransactionalReconciler struct {
	detector   *ForkDetector
	reconciler *SplitBrainReconciler
	store      StateStore
	telemetry  *ReconciliationTelemetry
}

// NewTransactionalReconciler wires together fork detection, arbitration, checkpointed storage, and telemetry.
func NewTransactionalReconciler(
	detector *ForkDetector,
	reconciler *SplitBrainReconciler,
	store StateStore,
	telemetry *ReconciliationTelemetry,
) (*TransactionalReconciler, error) {
	if reconciler == nil {
		return nil, ErrInvalidClusterTopology
	}
	if store == nil {
		return nil, errors.New("state store cannot be nil")
	}
	if detector == nil {
		detector = NewForkDetector()
	}
	if telemetry == nil {
		telemetry = NewReconciliationTelemetry()
	}
	return &TransactionalReconciler{
		detector:   detector,
		reconciler: reconciler,
		store:      store,
		telemetry:  telemetry,
	}, nil
}

// Detector returns the configured ForkDetector.
func (tr *TransactionalReconciler) Detector() *ForkDetector {
	if tr == nil {
		return nil
	}
	return tr.detector
}

// Telemetry returns the configured ReconciliationTelemetry collector.
func (tr *TransactionalReconciler) Telemetry() *ReconciliationTelemetry {
	if tr == nil {
		return nil
	}
	return tr.telemetry
}

// DetectAndRecordForks scans recorded partitions and increments telemetry if a fork is detected.
func (tr *TransactionalReconciler) DetectAndRecordForks() ForkReport {
	if tr == nil || tr.detector == nil {
		return ForkReport{DetectedAt: time.Now().UTC(), Divergences: make([]DivergencePair, 0)}
	}
	report := tr.detector.DetectForks()
	if report.Detected {
		tr.telemetry.RecordForkDetected()
	}
	return report
}

// ReconcileWithRollback arbitrates fork proposals and applies the winner under a fail-closed rollback boundary.
func (tr *TransactionalReconciler) ReconcileWithRollback(ctx context.Context, proposals []*ForkProposal) (*ReconciliationResult, error) {
	if tr == nil || tr.reconciler == nil || tr.store == nil {
		return nil, errors.New("transactional reconciler is not initialized")
	}

	tr.telemetry.RecordAttempt()

	checkpoint, err := tr.store.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("capture pre-reconciliation checkpoint: %w", err)
	}

	res, err := tr.reconciler.ArbitrateFork(ctx, proposals)
	if err != nil {
		tr.recordArbitrationError(err)
		return nil, err
	}

	if applyErr := tr.store.Apply(res.Winner.StateHash, res.Winner.Payload, res.HealedClock); applyErr != nil {
		return nil, tr.rollbackCheckpoint(checkpoint, applyErr)
	}

	tr.telemetry.RecordSuccess(res.ArbitratedAt)
	return res, nil
}

func (tr *TransactionalReconciler) recordArbitrationError(err error) {
	switch {
	case errors.Is(err, ErrQuorumShortfall):
		tr.telemetry.RecordSubQuorumRejection(err.Error())
	case errors.Is(err, ErrVoterEquivocation):
		tr.telemetry.RecordEquivocationRejection(err.Error())
	}
}

func (tr *TransactionalReconciler) rollbackCheckpoint(checkpoint []byte, applyErr error) error {
	if restoreErr := tr.store.Restore(checkpoint); restoreErr != nil {
		tr.telemetry.RecordRollbackFailure(restoreErr.Error())
		return errors.Join(
			fmt.Errorf("%w: %v", ErrRollbackRequired, applyErr),
			fmt.Errorf("%w: %v", ErrRollbackFailed, restoreErr),
		)
	}
	tr.telemetry.RecordRollbackExecuted(applyErr.Error())
	return fmt.Errorf("%w: %v", ErrRollbackRequired, applyErr)
}
