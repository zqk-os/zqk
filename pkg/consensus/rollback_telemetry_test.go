package consensus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type faultInjectingStore struct {
	*InMemoryStateStore
	snapshotErr error
	applyErr    error
	restoreErr  error
	corruptOnAp bool
}

func (f *faultInjectingStore) Snapshot() ([]byte, error) {
	if f.snapshotErr != nil {
		return nil, f.snapshotErr
	}
	return f.InMemoryStateStore.Snapshot()
}

func (f *faultInjectingStore) Apply(stateHash string, payload []byte, healedClock *VectorClock) error {
	if f.corruptOnAp {
		if err := f.InMemoryStateStore.Apply("corrupted-partial-hash", []byte("corrupted-bytes"), healedClock); err != nil {
			return err
		}
	}
	if f.applyErr != nil {
		return f.applyErr
	}
	return f.InMemoryStateStore.Apply(stateHash, payload, healedClock)
}

func (f *faultInjectingStore) Restore(snapshot []byte) error {
	if f.restoreErr != nil {
		return f.restoreErr
	}
	return f.InMemoryStateStore.Restore(snapshot)
}

func TestTransactionalReconciler_SubQuorumAndEquivocationZeroMutation(t *testing.T) {
	initClock := mustClock(t, map[string]uint64{"n1": 1})
	store := NewInMemoryStateStore("hash-initial", []byte("initial-state"), initClock)
	reconciler, err := NewSplitBrainReconciler(5)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}
	tr, err := NewTransactionalReconciler(nil, reconciler, store, nil)
	if err != nil {
		t.Fatalf("NewTransactionalReconciler: %v", err)
	}

	// Sub-quorum attempt (2 of 5 votes < 3 threshold) must fail closed with zero mutation.
	_, err = tr.ReconcileWithRollback(context.Background(), []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-minority",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n1": 2}),
			Payload:   []byte("minority-payload"),
			Voters:    []string{"v1", "v2"},
		},
	})
	if !errors.Is(err, ErrQuorumShortfall) {
		t.Fatalf("expected ErrQuorumShortfall, got %v", err)
	}
	if store.StateHash() != "hash-initial" || !bytes.Equal(store.Payload(), []byte("initial-state")) {
		t.Fatalf("sub-quorum rejection mutated store: hash=%q payload=%q", store.StateHash(), store.Payload())
	}

	// Equivocation attempt must fail closed with zero mutation.
	_, err = tr.ReconcileWithRollback(context.Background(), []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-a",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n1": 2}),
			Payload:   []byte("a"),
			Voters:    []string{"v1", "v2", "v3"},
		},
		{
			ClusterID: "c2",
			StateHash: "hash-b",
			Epoch:     2,
			Clock:     mustClock(t, map[string]uint64{"n2": 2}),
			Payload:   []byte("b"),
			Voters:    []string{"v3", "v4"},
		},
	})
	if !errors.Is(err, ErrVoterEquivocation) {
		t.Fatalf("expected ErrVoterEquivocation, got %v", err)
	}
	if store.StateHash() != "hash-initial" || store.Clock().Get("n1") != 1 {
		t.Fatalf("equivocation rejection mutated store")
	}

	snap := tr.Telemetry().Snapshot()
	if snap.ReconciliationsAttempted != 2 || snap.SubQuorumRejections != 1 || snap.EquivocationRejections != 1 || snap.ReconciliationsSucceeded != 0 {
		t.Fatalf("unexpected telemetry snapshot: %+v", snap)
	}
	if snap.LastRejectionReason == "" {
		t.Fatalf("expected non-empty LastRejectionReason")
	}
}

func newTestTransactionalReconciler(t *testing.T, totalNodes int, store StateStore) *TransactionalReconciler {
	t.Helper()
	reconciler, err := NewSplitBrainReconciler(totalNodes)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}
	tr, err := NewTransactionalReconciler(NewForkDetector(), reconciler, store, NewReconciliationTelemetry())
	if err != nil {
		t.Fatalf("NewTransactionalReconciler: %v", err)
	}
	return tr
}

func TestTransactionalReconciler_ApplyFailureTriggersByteForByteRollback(t *testing.T) {
	initClock := mustClock(t, map[string]uint64{"n1": 2, "n2": 1})
	baseStore := NewInMemoryStateStore("hash-baseline", []byte("baseline-exact-bytes"), initClock)
	faultStore := &faultInjectingStore{
		InMemoryStateStore: baseStore,
		applyErr:           errors.New("disk I/O failure during commit"),
		corruptOnAp:        true,
	}
	tr := newTestTransactionalReconciler(t, 3, faultStore)

	proposals := []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-winner",
			Epoch:     5,
			Clock:     mustClock(t, map[string]uint64{"n1": 5, "n2": 3}),
			Payload:   []byte("winner-payload"),
			Voters:    []string{"v1", "v2"},
		},
	}

	_, err := tr.ReconcileWithRollback(context.Background(), proposals)
	if !errors.Is(err, ErrRollbackRequired) {
		t.Fatalf("expected ErrRollbackRequired, got %v", err)
	}
	if errors.Is(err, ErrRollbackFailed) {
		t.Fatalf("did not expect ErrRollbackFailed when restore succeeded")
	}
	if baseStore.StateHash() != "hash-baseline" || !bytes.Equal(baseStore.Payload(), []byte("baseline-exact-bytes")) {
		t.Fatalf("rollback failed to restore baseline byte-for-byte: hash=%q payload=%q", baseStore.StateHash(), baseStore.Payload())
	}
	if baseStore.Clock().Get("n1") != 2 || baseStore.Clock().Get("n2") != 1 {
		t.Fatalf("rollback failed to restore vector clock: %v", baseStore.Clock().Snapshot())
	}

	snap := tr.Telemetry().Snapshot()
	if snap.RollbacksExecuted != 1 || snap.RollbackFailures != 0 || snap.ReconciliationsSucceeded != 0 {
		t.Fatalf("unexpected telemetry after rollback: %+v", snap)
	}
}

func TestTransactionalReconciler_DoubleFaultAndSuccessLifecycle(t *testing.T) {
	initClock := mustClock(t, map[string]uint64{"n1": 1})
	baseStore := NewInMemoryStateStore("hash-init", []byte("init"), initClock)
	faultStore := &faultInjectingStore{
		InMemoryStateStore: baseStore,
		applyErr:           errors.New("apply failure"),
		restoreErr:         errors.New("restore storage unavailable"),
	}
	tr := newTestTransactionalReconciler(t, 3, faultStore)

	proposals := []*ForkProposal{
		{
			ClusterID: "c1",
			StateHash: "hash-healed",
			Epoch:     3,
			Clock:     mustClock(t, map[string]uint64{"n1": 3, "n2": 2}),
			Payload:   []byte("healed-payload"),
			Voters:    []string{"v1", "v2"},
		},
	}

	_, err := tr.ReconcileWithRollback(context.Background(), proposals)
	if !errors.Is(err, ErrRollbackRequired) || !errors.Is(err, ErrRollbackFailed) {
		t.Fatalf("expected joined ErrRollbackRequired + ErrRollbackFailed, got %v", err)
	}
	if tr.Telemetry().Snapshot().RollbackFailures != 1 {
		t.Fatalf("expected RollbackFailures == 1")
	}

	// Snapshot failure returns error before arbitration.
	faultStore.snapshotErr = errors.New("checkpoint error")
	if _, err := tr.ReconcileWithRollback(context.Background(), proposals); err == nil {
		t.Fatalf("expected error on snapshot failure")
	}

	// Clear faults and verify clean reconciliation + fork detection telemetry.
	faultStore.snapshotErr = nil
	faultStore.applyErr = nil
	faultStore.restoreErr = nil

	if err := tr.Detector().RecordPartitionState(&PartitionState{
		ClusterID: "c1", PartitionID: "p1", StateHash: "h1", Epoch: 1, Clock: mustClock(t, map[string]uint64{"n1": 2}),
	}); err != nil {
		t.Fatalf("record p1: %v", err)
	}
	if err := tr.Detector().RecordPartitionState(&PartitionState{
		ClusterID: "c2", PartitionID: "p2", StateHash: "h2", Epoch: 1, Clock: mustClock(t, map[string]uint64{"n2": 2}),
	}); err != nil {
		t.Fatalf("record p2: %v", err)
	}
	report := tr.DetectAndRecordForks()
	if !report.Detected {
		t.Fatalf("expected fork detected")
	}

	res, err := tr.ReconcileWithRollback(context.Background(), proposals)
	if err != nil {
		t.Fatalf("expected clean reconciliation, got %v", err)
	}
	if res.Winner.StateHash != "hash-healed" || baseStore.StateHash() != "hash-healed" {
		t.Fatalf("expected store updated to hash-healed")
	}

	snap := tr.Telemetry().Snapshot()
	if snap.ForksDetected != 1 || snap.ReconciliationsSucceeded != 1 || snap.LastHealedAt.IsZero() {
		t.Fatalf("unexpected telemetry after success: %+v", snap)
	}
	tr.Telemetry().Reset()
	if tr.Telemetry().Snapshot().ReconciliationsSucceeded != 0 {
		t.Fatalf("expected zeroed telemetry after Reset")
	}
}

func TestRollbackTelemetry_NilGuardsAndStoreBoundaries(t *testing.T) {
	var nilTel *ReconciliationTelemetry
	nilTel.RecordForkDetected()
	nilTel.RecordAttempt()
	nilTel.RecordSuccess(time.Time{})
	nilTel.RecordSubQuorumRejection("r")
	nilTel.RecordEquivocationRejection("r")
	nilTel.RecordRollbackExecuted("r")
	nilTel.RecordRollbackFailure("r")
	nilTel.Reset()
	if nilTel.Snapshot().ForksDetected != 0 {
		t.Fatalf("expected zero snapshot on nil telemetry")
	}

	tel := NewReconciliationTelemetry()
	tel.RecordSuccess(time.Time{})
	if tel.Snapshot().LastHealedAt.IsZero() {
		t.Fatalf("expected zero healedAt to default to now")
	}

	var nilStore *InMemoryStateStore
	if _, err := nilStore.Snapshot(); err == nil {
		t.Fatalf("expected error on nil store Snapshot")
	}
	if err := nilStore.Apply("h", nil, NewVectorClock()); err == nil {
		t.Fatalf("expected error on nil store Apply")
	}
	if err := nilStore.Restore([]byte("{}")); err == nil {
		t.Fatalf("expected error on nil store Restore")
	}
	if nilStore.StateHash() != "" || nilStore.Payload() != nil || nilStore.Clock() != nil {
		t.Fatalf("expected zero values on nil store getters")
	}

	store := NewInMemoryStateStore("h0", nil, nil)
	if store.Payload() != nil {
		t.Fatalf("expected nil payload when initialized with nil")
	}
	if err := store.Apply("", nil, NewVectorClock()); !errors.Is(err, ErrEmptyHash) {
		t.Fatalf("expected ErrEmptyHash on empty stateHash, got %v", err)
	}
	if err := store.Apply("h1", nil, nil); err == nil {
		t.Fatalf("expected error on nil healedClock")
	}
	if err := store.Restore(nil); err == nil {
		t.Fatalf("expected error on empty rollback snapshot")
	}
	if err := store.Restore([]byte("not-json")); err == nil {
		t.Fatalf("expected error on corrupt rollback snapshot")
	}
	if err := store.Restore([]byte(`{"state_hash":"h","clock":{"":1}}`)); err == nil {
		t.Fatalf("expected error on invalid clock node ID in snapshot")
	}

	reconciler, err := NewSplitBrainReconciler(3)
	if err != nil {
		t.Fatalf("NewSplitBrainReconciler: %v", err)
	}
	if _, err := NewTransactionalReconciler(nil, nil, store, nil); !errors.Is(err, ErrInvalidClusterTopology) {
		t.Fatalf("expected ErrInvalidClusterTopology on nil reconciler")
	}
	if _, err := NewTransactionalReconciler(nil, reconciler, nil, nil); err == nil {
		t.Fatalf("expected error on nil store")
	}

	var nilTR *TransactionalReconciler
	if nilTR.Detector() != nil || nilTR.Telemetry() != nil {
		t.Fatalf("expected nil getters on nil TransactionalReconciler")
	}
	if nilTR.DetectAndRecordForks().Detected {
		t.Fatalf("expected no fork on nil TransactionalReconciler")
	}
	if _, err := nilTR.ReconcileWithRollback(context.Background(), nil); err == nil {
		t.Fatalf("expected error on nil TransactionalReconciler.ReconcileWithRollback")
	}
}

func TestTransactionalReconciler_ConcurrentStress(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := NewInMemoryStateStore("hash-0", []byte("init"), mustClock(t, map[string]uint64{"n0": 1}))
	tr := newTestTransactionalReconciler(t, 3, store)

	const workers = 6
	const rounds = 15
	var wg sync.WaitGroup
	errCh := make(chan error, workers*rounds)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		workerID := w
		goroutinelabels.NewGoroutine("consensus_reconciler_stress", "concurrent transactional reconciliation").StartSimple(func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				if err := ctx.Err(); err != nil {
					errCh <- err
					return
				}
				clk := NewVectorClock()
				if err := clk.Tick(fmt.Sprintf("node-%d", workerID)); err != nil {
					errCh <- err
					return
				}
				_, recErr := tr.ReconcileWithRollback(ctx, []*ForkProposal{
					{
						ClusterID: fmt.Sprintf("cluster-%d", workerID),
						StateHash: fmt.Sprintf("hash-%d-%d", workerID, r),
						Epoch:     int64(r + 1),
						Clock:     clk,
						Payload:   []byte(fmt.Sprintf("state-%d-%d", workerID, r)),
						Voters:    []string{"v1", "v2"},
					},
				})
				if recErr != nil {
					errCh <- recErr
					return
				}
				snap := tr.Telemetry().Snapshot()
				if snap.ReconciliationsAttempted < 1 {
					errCh <- errors.New("expected positive ReconciliationsAttempted")
					return
				}
			}
		})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent reconciliation failed: %v", err)
	}

	snap := tr.Telemetry().Snapshot()
	if snap.ReconciliationsSucceeded != workers*rounds {
		t.Fatalf("expected %d succeeded reconciliations, got %d", workers*rounds, snap.ReconciliationsSucceeded)
	}
}

func TestConsensusSplitBrain_AllNewFilesASTAudit(t *testing.T) {
	auditor := qa.NewASTAuditor()
	targetFiles := []string{
		"vector_clock.go",
		"fork_detector.go",
		"fork_detector_test.go",
		"reconciler.go",
		"reconciler_test.go",
		"rollback_telemetry.go",
		"rollback_telemetry_test.go",
	}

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
