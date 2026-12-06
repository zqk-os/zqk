package cli

import (
	"errors"
	"testing"
)

func TestCommandExecutionTracker_NilCtxAndDurationGuards(t *testing.T) {
	var nilTracker *CommandExecutionTracker
	nilTracker.SetCommand("cmd", []string{"a"})
	nilTracker.SetNormalizedCommand("cmd")
	nilTracker.SetContext("PRI-1", "WS-1", "MIL-1")
	nilTracker.SetActor("agent", []string{"tpm"})
	nilTracker.SetFlags(map[string]any{"k": "v"})
	nilTracker.RecordObjectCreated("BLI-1")
	nilTracker.RecordObjectUpdated("BLI-2")
	nilTracker.RecordObjectDeleted("BLI-3")
	nilTracker.SetOutcome(true, 0, nil, false)
	if m := nilTracker.ToCommandMetric(); m == nil {
		t.Fatal("nil ToCommandMetric returned nil")
	}

	if got := ExtractFlagsFromCommand(nil); len(got) != 0 {
		t.Fatalf("ExtractFlagsFromCommand(nil) = %v, want empty", got)
	}
	if got := GetTrackerFromContext(nil); got != nil {
		t.Fatalf("GetTrackerFromContext(nil) = %v, want nil", got)
	}
	tracker := NewCommandExecutionTracker()
	ctx := WithTracker(nil, tracker)
	if GetTrackerFromContext(ctx) != tracker {
		t.Fatal("WithTracker(nil, tracker) did not attach tracker")
	}

	// Unset EndTime must yield 0 duration, not negative duration
	if m := tracker.ToCommandMetric(); m.Duration < 0 {
		t.Fatalf("ToCommandMetric before SetOutcome returned negative duration: %v", m.Duration)
	}

	// SetOutcome with nil error must clear previous error
	tracker.SetOutcome(false, 1, errors.New("boom"), false)
	tracker.SetOutcome(true, 0, nil, false)
	if m := tracker.ToCommandMetric(); m.Error != "" {
		t.Fatalf("SetOutcome(nil) did not clear previous error: got %q", m.Error)
	}
}
