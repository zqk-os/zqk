package ux

import (
	"testing"
)

func TestSpinner_InteractiveClearSuppressAndStopPaths(t *testing.T) {
	// Save and restore global spinner state.
	origInteractive := IsInteractive()
	origSuppressed := IsSuppressed()
	t.Cleanup(func() {
		SetInteractive(origInteractive)
		SetSuppressed(origSuppressed)
		ClearSpinner()
	})

	// determineIsTTY returns false when CI is set.
	t.Setenv("CI", "true")
	if determineIsTTY() {
		t.Fatalf("expected determineIsTTY=false under CI=true")
	}

	// Interactive mode: ClearSpinner stops active spinner cleanly.
	SetSuppressed(false)
	SetInteractive(true)
	StartSpinner("working")
	ClearSpinner()

	// StopSpinner on inactive spinner is a no-op.
	StopSpinner(true, "already stopped")

	// StopSpinner with success=true and success=false on active spinner.
	StartSpinner("step ok")
	StopSpinner(true, "done ok")

	StartSpinner("step fail")
	StopSpinner(false, "done fail")

	// SetSuppressed(true) while spinner is active stops the spinner.
	StartSpinner("active before suppress")
	SetSuppressed(true)
	if !IsSuppressed() {
		t.Fatalf("expected IsSuppressed=true")
	}
}
