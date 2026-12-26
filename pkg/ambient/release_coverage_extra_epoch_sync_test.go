package ambient

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestReleaseCoverageExtraEpochBoundaryAndCheckpointEncoding(t *testing.T) {
	if EpochState("bogus").IsValid() || !EpochStateActive.IsValid() || EpochStateCommitted.String() != "committed" {
		t.Fatal("epoch state validation is wrong")
	}
	if ChecksumAlgorithm("md5").IsValid() || !ChecksumCRC32.IsValid() || ChecksumSHA256.String() != "sha256" {
		t.Fatal("checksum algorithm validation is wrong")
	}

	var nilBoundary *EpochBoundary
	if !errors.Is(nilBoundary.Validate(), ErrNilEpochBoundary) || nilBoundary.Clone() != nil {
		t.Fatal("nil epoch boundary was accepted")
	}
	if _, err := nilBoundary.Serialize(); !errors.Is(err, ErrNilEpochBoundary) {
		t.Fatalf("nil boundary serialize error = %v", err)
	}
	if err := (&EpochBoundary{State: EpochStateActive}).Validate(); !errors.Is(err, ErrInvalidEpochID) {
		t.Fatalf("missing epoch id error = %v", err)
	}
	if err := (&EpochBoundary{EpochID: "epoch-1", State: "bogus"}).Validate(); !errors.Is(err, ErrInvalidEpochState) {
		t.Fatalf("invalid epoch state error = %v", err)
	}

	boundary := &EpochBoundary{
		EpochID: "epoch-1",
		State:   EpochStateActive,
		Arrivals: map[string]*ParticipantArrival{
			"agent-a": {AgentID: "agent-a", StateHash: "hash-a"},
		},
		Metadata: map[string]string{"source": "test"},
	}
	clone := boundary.Clone()
	clone.Arrivals["agent-a"].StateHash = "changed"
	clone.Metadata["source"] = "changed"
	if boundary.Arrivals["agent-a"].StateHash != "hash-a" || boundary.Metadata["source"] != "test" {
		t.Fatal("epoch boundary clone shares mutable state")
	}
	data, err := boundary.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DeserializeEpochBoundary(data)
	if err != nil || decoded.EpochID != "epoch-1" || decoded.Arrivals["agent-a"].AgentID != "agent-a" {
		t.Fatalf("decoded boundary = %+v, err %v", decoded, err)
	}
	if _, err := DeserializeEpochBoundary(nil); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("empty boundary error = %v", err)
	}
	if _, err := DeserializeEpochBoundary([]byte("{")); err == nil {
		t.Fatal("invalid boundary JSON decoded")
	}
	if _, err := DeserializeEpochBoundary([]byte(`{"state":"active"}`)); !errors.Is(err, ErrInvalidEpochID) {
		t.Fatalf("boundary without id error = %v", err)
	}

	var nilSnapshot *SwarmCheckpointSnapshot
	if !errors.Is(nilSnapshot.Validate(), ErrNilCheckpointSnapshot) || nilSnapshot.Clone() != nil {
		t.Fatal("nil checkpoint was accepted")
	}
	if _, err := nilSnapshot.Serialize(); !errors.Is(err, ErrNilCheckpointSnapshot) {
		t.Fatalf("nil checkpoint serialize error = %v", err)
	}
	if err := (&SwarmCheckpointSnapshot{Algorithm: ChecksumSHA256}).Validate(); !errors.Is(err, ErrInvalidCheckpointID) {
		t.Fatalf("missing checkpoint id error = %v", err)
	}
	if err := (&SwarmCheckpointSnapshot{CheckpointID: "chk-1", Algorithm: "md5"}).Validate(); !errors.Is(err, ErrInvalidChecksumAlgorithm) {
		t.Fatalf("invalid algorithm error = %v", err)
	}
	snapshot := &SwarmCheckpointSnapshot{
		CheckpointID:  "chk-1",
		Algorithm:     ChecksumSHA256,
		AgentStates:   map[string]string{"agent-a": "h1"},
		IntentOffsets: map[string]uint64{"agent-a": 3},
		Metadata:      map[string]string{"k": "v"},
	}
	snapshotClone := snapshot.Clone()
	snapshotClone.AgentStates["agent-a"] = "changed"
	snapshotClone.IntentOffsets["agent-a"] = 9
	snapshotClone.Metadata["k"] = "changed"
	if snapshot.AgentStates["agent-a"] != "h1" || snapshot.IntentOffsets["agent-a"] != 3 || snapshot.Metadata["k"] != "v" {
		t.Fatal("checkpoint clone shares mutable state")
	}
	if snapshotClone.ParticipantHashes["agent-a"] != "changed" {
		t.Fatal("checkpoint clone did not align participant hashes")
	}
	raw, err := snapshot.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	decodedSnapshot, err := DeserializeCheckpointSnapshot(raw)
	if err != nil || decodedSnapshot.CheckpointID != "chk-1" {
		t.Fatalf("decoded checkpoint = %+v, err %v", decodedSnapshot, err)
	}
	if _, err := DeserializeCheckpointSnapshot(nil); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("empty checkpoint error = %v", err)
	}
	if _, err := DeserializeCheckpointSnapshot([]byte("{")); err == nil {
		t.Fatal("invalid checkpoint JSON decoded")
	}
	if _, err := DeserializeCheckpointSnapshot([]byte(`{"algorithm":"sha256"}`)); !errors.Is(err, ErrInvalidCheckpointID) {
		t.Fatalf("checkpoint without id error = %v", err)
	}

	if err := ValidateMonotonicTransition(1, 2); err != nil {
		t.Fatalf("sequential transition error = %v", err)
	}
	if err := ValidateMonotonicTransition(1, 3); !errors.Is(err, ErrInvalidMonotonicTransition) {
		t.Fatalf("skipped transition error = %v", err)
	}
	sha, err := ComputeStateChecksum([]byte("state"), ChecksumSHA256)
	if err != nil || len(sha) != 64 {
		t.Fatalf("sha256 checksum = %q, err %v", sha, err)
	}
	crc, err := ComputeStateChecksum([]byte("state"), ChecksumCRC32)
	if err != nil || len(crc) != 8 {
		t.Fatalf("crc32 checksum = %q, err %v", crc, err)
	}
	if _, err := ComputeStateChecksum([]byte("state"), "md5"); !errors.Is(err, ErrInvalidChecksumAlgorithm) {
		t.Fatalf("unsupported checksum error = %v", err)
	}

	marshaled, err := MarshalCheckpoint(EpochCheckpoint{EpochID: 4, StateData: map[string]string{"agent-a": "state"}})
	if err != nil {
		t.Fatal(err)
	}
	cp, err := UnmarshalCheckpoint(marshaled)
	if err != nil || cp == nil || cp.CheckpointID != "chk-4" || cp.EpochNumber != 4 || cp.Algorithm != ChecksumSHA256 {
		t.Fatalf("round-tripped checkpoint = %+v, err %v", cp, err)
	}
	if _, err := UnmarshalCheckpoint(nil); !errors.Is(err, ErrCorruptPayload) {
		t.Fatalf("empty payload error = %v", err)
	}
	if _, err := UnmarshalCheckpoint([]byte("{")); !errors.Is(err, ErrCorruptPayload) {
		t.Fatalf("invalid payload error = %v", err)
	}
	if _, err := UnmarshalCheckpoint([]byte(`{"checkpoint_id":"chk"}`)); !errors.Is(err, ErrCorruptPayload) {
		t.Fatalf("payload without state error = %v", err)
	}
	agentOnly, _ := json.Marshal(map[string]any{
		"agent_states":   map[string]string{"a": "1"},
		"state_checksum": ComputeChecksum(map[string]string{"a": "1"}),
		"epoch_id":       7,
	})
	cp, err = UnmarshalCheckpoint(agentOnly)
	if err != nil || cp.EpochNumber != 7 || cp.StateData["a"] != "1" {
		t.Fatalf("agent state checkpoint = %+v, err %v", cp, err)
	}
	for _, field := range []string{"checksum", "state_checksum", "aggregate_checksum"} {
		bad := map[string]any{
			"state_data": map[string]string{"a": "1"},
			"checksum":   ComputeChecksum(map[string]string{"a": "1"}),
		}
		bad[field] = "mismatch"
		payload, _ := json.Marshal(bad)
		if _, err := UnmarshalCheckpoint(payload); !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("%s mismatch error = %v", field, err)
		}
	}
	if _, err := UnmarshalCheckpoint([]byte(`{"state_data":{"a":"1"}}`)); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("missing checksum error = %v", err)
	}
}

func TestReleaseCoverageExtraEpochBarrierLifecycle(t *testing.T) {
	ctx := context.Background()
	var nilSync *EpochSynchronizer
	if !errors.Is(nilSync.RegisterParticipant("a"), ErrNilEpochSynchronizer) {
		t.Fatal("nil synchronizer registered a participant")
	}
	if nilSync.CurrentEpoch() != nil || len(nilSync.GetHistory()) != 0 || nilSync.LatestCheckpoint() != nil || len(nilSync.History()) != 0 {
		t.Fatal("nil synchronizer returned state")
	}
	if _, err := nilSync.CommitCheckpoint(1, nil); !errors.Is(err, ErrNilEpochSynchronizer) {
		t.Fatalf("nil checkpoint commit error = %v", err)
	}
	if _, err := nilSync.RecoverFromSnapshot(nil, nil); !errors.Is(err, ErrNilEpochSynchronizer) {
		t.Fatalf("nil recovery error = %v", err)
	}
	if !errors.Is(nilSync.Close(), ErrNilEpochSynchronizer) || !errors.Is(nilSync.AdvanceEpoch(1), ErrNilEpochSynchronizer) {
		t.Fatal("nil synchronizer accepted close or advance")
	}

	empty := NewEpochSynchronizer(EpochSynchronizerConfig{MinParticipants: 2})
	if _, err := empty.StartEpoch(ctx, 1); !errors.Is(err, ErrMinParticipantsNotMet) {
		t.Fatalf("insufficient participants error = %v", err)
	}
	if err := empty.RegisterParticipant(" "); !errors.Is(err, ErrEmptyAgentID) {
		t.Fatalf("blank participant error = %v", err)
	}

	syncer := NewEpochSynchronizerWithParticipants([]string{"agent-a", " agent-b ", "", "agent-a"}, EpochSynchronizerConfig{
		EpochTimeout: 50 * time.Millisecond,
		ChecksumAlgo: ChecksumCRC32,
	})
	if err := syncer.RegisterParticipant("agent-a"); !errors.Is(err, ErrAgentAlreadyRegistered) {
		t.Fatalf("duplicate participant error = %v", err)
	}
	if err := syncer.DeregisterParticipant("missing"); !errors.Is(err, ErrParticipantNotRegistered) {
		t.Fatalf("missing deregistration error = %v", err)
	}
	if err := syncer.RegisterParticipant("agent-c"); err != nil {
		t.Fatal(err)
	}
	if err := syncer.DeregisterParticipant("agent-c"); err != nil {
		t.Fatalf("deregister: %v", err)
	}

	if _, err := syncer.ArriveAtBarrier(ctx, "agent-a", 1, "hash"); !errors.Is(err, ErrEpochNotActive) {
		t.Fatalf("arrival before start error = %v", err)
	}
	boundary, err := syncer.StartEpoch(ctx, 1)
	if err != nil || boundary.EpochNumber != 1 || boundary.ParticipantCount != 2 || boundary.State != EpochStateActive {
		t.Fatalf("started epoch = %+v, err %v", boundary, err)
	}
	if _, err := syncer.StartEpoch(ctx, 2); !errors.Is(err, ErrEpochAlreadyStarted) {
		t.Fatalf("second start error = %v", err)
	}
	if _, err := syncer.CommitEpoch(ctx, 1); !errors.Is(err, ErrEpochBarrierNotMet) {
		t.Fatalf("commit before barrier error = %v", err)
	}
	if _, err := syncer.CommitEpoch(ctx, 9); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("commit mismatch error = %v", err)
	}

	if _, err := syncer.ArriveAtBarrier(ctx, "", 1, "hash"); !errors.Is(err, ErrEmptyAgentID) {
		t.Fatalf("blank arrival error = %v", err)
	}
	if _, err := syncer.ArriveAtBarrier(ctx, "agent-a", 1, " "); !errors.Is(err, ErrEmptyStateHash) {
		t.Fatalf("blank state hash error = %v", err)
	}
	if _, err := syncer.ArriveAtBarrier(ctx, "stranger", 1, "hash"); !errors.Is(err, ErrParticipantNotRegistered) {
		t.Fatalf("unregistered arrival error = %v", err)
	}
	if _, err := syncer.ArriveAtBarrier(ctx, "agent-a", 0, "hash"); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale arrival error = %v", err)
	}
	if _, err := syncer.ArriveAtBarrier(ctx, "agent-a", 2, "hash"); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("future arrival error = %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := syncer.ArriveAtBarrier(cancelled, "agent-a", 1, "hash-a"); !errors.Is(err, ErrBarrierTimeout) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled barrier error = %v", err)
	}
	if _, err := syncer.ArriveAtBarrier(ctx, "agent-a", 1, "hash-a"); !errors.Is(err, ErrParticipantAlreadyArrived) {
		t.Fatalf("duplicate arrival error = %v", err)
	}

	released, err := syncer.ArriveAtBarrier(ctx, "agent-b", 1, "hash-b")
	if err != nil || released.State != EpochStateSynchronizing || len(released.Arrivals) != 2 {
		t.Fatalf("released barrier = %+v, err %v", released, err)
	}
	snapshot, err := syncer.CommitEpoch(ctx, 1)
	if err != nil || snapshot.Algorithm != ChecksumCRC32 || snapshot.AgentStates["agent-b"] != "hash-b" || len(snapshot.StateChecksum) != 8 {
		t.Fatalf("committed snapshot = %+v, err %v", snapshot, err)
	}
	if syncer.CurrentEpoch().State != EpochStateCommitted {
		t.Fatalf("current epoch state = %s", syncer.CurrentEpoch().State)
	}
	if len(syncer.GetHistory()) != 1 || len(syncer.History()) != 1 || syncer.LatestCheckpoint().EpochNumber != 1 {
		t.Fatal("committed checkpoint missing from history")
	}
	if _, err := syncer.StartEpoch(ctx, 1); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale restart error = %v", err)
	}
	if _, err := syncer.StartEpoch(ctx, 3); !errors.Is(err, ErrInvalidMonotonicTransition) {
		t.Fatalf("non-sequential restart error = %v", err)
	}
	next, err := syncer.StartEpoch(ctx, 2)
	if err != nil || next.EpochNumber != 2 {
		t.Fatalf("next epoch = %+v, err %v", next, err)
	}

	if err := syncer.Arrive(ctx, "stranger", 2); !errors.Is(err, ErrParticipantNotRegistered) {
		t.Fatalf("unregistered Arrive error = %v", err)
	}
	if err := syncer.Arrive(ctx, "agent-a", 1); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale Arrive error = %v", err)
	}
	if err := syncer.Arrive(ctx, "", 2); !errors.Is(err, ErrEmptyAgentID) {
		t.Fatalf("blank Arrive error = %v", err)
	}
	timeoutCtx, timeoutCancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer timeoutCancel()
	if err := syncer.Arrive(timeoutCtx, "agent-a", 2); !errors.Is(err, ErrBarrierTimeout) {
		t.Fatalf("waiting Arrive error = %v", err)
	}
	if err := syncer.Arrive(ctx, "agent-b", 2); err != nil {
		t.Fatalf("final Arrive: %v", err)
	}

	if err := syncer.AdvanceEpoch(2); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale advance error = %v", err)
	}
	if err := syncer.AdvanceEpoch(0); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("zero advance error = %v", err)
	}
	if err := syncer.AdvanceEpoch(5); err != nil || syncer.CurrentEpoch().EpochNumber != 5 {
		t.Fatalf("advance error = %v, epoch %+v", err, syncer.CurrentEpoch())
	}

	payload, err := MarshalCheckpoint(EpochCheckpoint{EpochNumber: 6, StateData: map[string]string{"agent-a": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := syncer.CommitCheckpoint(6, payload)
	if err != nil || recorded.StateData["agent-a"] != "x" {
		t.Fatalf("recorded checkpoint = %+v, err %v", recorded, err)
	}
	if _, err := syncer.CommitCheckpoint(1, payload); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale checkpoint error = %v", err)
	}
	if _, err := syncer.CommitCheckpoint(6, []byte("{")); !errors.Is(err, ErrCorruptPayload) {
		t.Fatalf("corrupt checkpoint commit error = %v", err)
	}

	recovered, err := syncer.RecoverFromSnapshot(payload, nil)
	if err != nil || recovered.StateData["agent-a"] != "x" {
		t.Fatalf("recovered checkpoint = %+v, err %v", recovered, err)
	}
	fallback := &SwarmCheckpointSnapshot{CheckpointID: "fallback"}
	recovered, err = syncer.RecoverFromSnapshot([]byte("{"), fallback)
	if !errors.Is(err, ErrCorruptPayload) || recovered.CheckpointID != "fallback" {
		t.Fatalf("fallback recovery = %+v, err %v", recovered, err)
	}
	if _, err := syncer.RecoverFromSnapshot([]byte("{"), nil); !errors.Is(err, ErrCorruptPayload) {
		t.Fatalf("recovery without fallback error = %v", err)
	}

	if err := syncer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := syncer.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
