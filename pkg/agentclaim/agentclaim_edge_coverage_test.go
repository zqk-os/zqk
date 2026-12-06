package agentclaim

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestSeatHeartbeat_EdgeGuards(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	if err := ArmSeatHeartbeat("", "seat-1", time.Minute); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	if err := ArmSeatHeartbeat(root, "   ", time.Minute); err == nil {
		t.Fatal("expected error for empty seatID")
	}
	if err := ArmSeatHeartbeat(root, "seat-default-cadence", 0); err != nil {
		t.Fatalf("ArmSeatHeartbeat(0 cadence): %v", err)
	}
	loaded, err := LoadSeatHeartbeat(root, "seat-default-cadence")
	if err != nil || loaded == nil || loaded.CadenceSeconds != int(DefaultSeatHeartbeatCadence.Seconds()) {
		t.Fatalf("expected default cadence timer, got loaded=%+v err=%v", loaded, err)
	}

	if err := ClearSeatHeartbeat("", "seat-1"); err != nil {
		t.Fatalf("ClearSeatHeartbeat empty root: %v", err)
	}
	if err := ClearSeatHeartbeat(root, ""); err != nil {
		t.Fatalf("ClearSeatHeartbeat empty seat: %v", err)
	}
	if got, err := LoadSeatHeartbeat("", "seat-1"); err != nil || got != nil {
		t.Fatalf("LoadSeatHeartbeat empty root: got=%v err=%v", got, err)
	}
	if got, err := LoadSeatHeartbeat(root, ""); err != nil || got != nil {
		t.Fatalf("LoadSeatHeartbeat empty seat: got=%v err=%v", got, err)
	}

	if err := RearmSeatHeartbeat(root, nil, time.Minute); err == nil {
		t.Fatal("expected error for nil timer in RearmSeatHeartbeat")
	}
	if err := writeSeatHeartbeat(root, nil); err == nil {
		t.Fatal("expected error for nil timer in writeSeatHeartbeat")
	}

	if !IsSeatHeartbeatPath("/tmp/seat-abc.seat.json") {
		t.Fatal("expected IsSeatHeartbeatPath true")
	}
	if IsSeatHeartbeatPath("/tmp/other.json") {
		t.Fatal("expected IsSeatHeartbeatPath false")
	}
}

func TestCheckinWriteQueue_TombstoneAndFlushingEdges(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	q := &CheckinWriteQueue{
		items:      make(map[string]checkinWriteRequest),
		shutdownCh: make(chan chan struct{}),
		doneCh:     make(chan struct{}),
	}

	path := CheckinTimerPath(root, "ATK-TOMB-1")
	if q.IsTombstoned(path) {
		t.Fatal("expected IsTombstoned false when tombstones map is nil")
	}

	// Tombstone initializes nil tombstones map and suppresses Get and writeDirect.
	q.Tombstone(path)
	if !q.IsTombstoned(path) {
		t.Fatal("expected IsTombstoned true after Tombstone")
	}
	if got, ok := q.Get(path); ok || got != nil {
		t.Fatalf("expected Get to miss tombstoned path, got %+v ok=%v", got, ok)
	}
	if err := q.writeDirect(root, &CheckinTimer{TaskID: "ATK-TOMB-1"}); err != nil {
		t.Fatalf("writeDirect on tombstoned path should return nil, got %v", err)
	}

	// Get serves from flushing map when not in items.
	flushPath := CheckinTimerPath(root, "ATK-FLUSH-1")
	q.flushing = map[string]checkinWriteRequest{
		flushPath: {projectRoot: root, timer: &CheckinTimer{TaskID: "ATK-FLUSH-1", ClaimedBy: "seat-a"}},
	}
	got, ok := q.Get(flushPath)
	if !ok || got == nil || got.ClaimedBy != "seat-a" {
		t.Fatalf("expected Get from flushing map, got %+v ok=%v", got, ok)
	}

	// Flush on empty items returns immediately.
	q.flush()
}

func TestCheckinAndGateAndProvenance_EdgePaths(t *testing.T) {
	t.Parallel()

	if got, err := LoadCheckin("", "ATK-1"); err != nil || got != nil {
		t.Fatalf("LoadCheckin empty root: got=%v err=%v", got, err)
	}
	if got, err := LoadCheckin(t.TempDir(), ""); err != nil || got != nil {
		t.Fatalf("LoadCheckin empty task: got=%v err=%v", got, err)
	}

	var nilTimer *CheckinTimer
	if nilTimer.Expired(time.Now()) {
		t.Fatal("expected nil timer Expired=false")
	}
	if !(&CheckinTimer{ExpiresAt: "not-a-timestamp"}).Expired(time.Now()) {
		t.Fatal("expected invalid timestamp Expired=true (fail-closed)")
	}

	if !containsFold([]string{"Alpha", "Beta"}, "beta") {
		t.Fatal("expected containsFold match")
	}
	if containsFold([]string{"Alpha"}, "gamma") {
		t.Fatal("expected containsFold miss")
	}
	if sanitizeClaimant("   ") == "" {
		t.Fatal("expected non-empty sanitized fallback for blank claimant")
	}

	// claimTargetIDs with nil task and []any refs.
	if ids := claimTargetIDs(nil, ClaimOptions{ForRef: "BLI-123"}); len(ids) != 1 || ids[0] != "BLI-123" {
		t.Fatalf("unexpected ids for nil task: %v", ids)
	}
	task := map[string]any{
		objects.FieldKeyRelatedObjectRefs: []any{"BLI-111", 42, "PRI-222"},
	}
	ids := claimTargetIDs(task, ClaimOptions{})
	if len(ids) != 2 {
		t.Fatalf("expected 2 IDs from []any refs, got %v", ids)
	}

	// stampClaimProvenance safely no-ops on nil provider / empty options.
	stampClaimProvenance(context.Background(), nil, nil, task, nil)
	stampClaimProvenance(context.Background(), nil, nil, task, []ClaimOptions{{ProjectRoot: ""}})
}
