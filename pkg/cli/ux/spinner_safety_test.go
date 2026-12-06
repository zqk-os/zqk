package ux

import (
	"errors"
	"os"
	"testing"
)

func TestStepTrackerNilAndZeroReceiverSafety(t *testing.T) {
	var nilTracker *StepTracker
	nilTracker.Update("detail")
	nilTracker.Complete("done")
	nilTracker.Fail("failed", errors.New("boom"))
	if got := nilTracker.Elapsed(); got != 0 {
		t.Fatalf("nilTracker.Elapsed() = %v, want 0", got)
	}

	zeroTracker := &StepTracker{}
	zeroTracker.runIfActive(nil)
	if got := zeroTracker.Elapsed(); got != 0 {
		t.Fatalf("zeroTracker.Elapsed() = %v, want 0", got)
	}
}

func TestClearLineIfInteractiveTypedNilFile(t *testing.T) {
	prevInteractive := IsInteractive()
	prevSuppressed := IsSuppressed()
	t.Cleanup(func() {
		SetInteractive(prevInteractive)
		SetSuppressed(prevSuppressed)
	})

	SetSuppressed(false)
	SetInteractive(true)

	var nilFile *os.File
	ClearLineIfInteractive(nilFile)
	ClearLineIfInteractive(nil)
}
