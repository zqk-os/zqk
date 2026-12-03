package process

import "testing"

func TestCommitGuardLifecycle(t *testing.T) {
	ResetCommandCommitted()
	if IsCommandCommitted() {
		t.Fatal("expected IsCommandCommitted=false after reset")
	}
	if HasActiveAtomicCommit() {
		t.Fatal("expected HasActiveAtomicCommit=false initially")
	}

	end1 := BeginAtomicCommit()
	end2 := BeginAtomicCommit()
	if !HasActiveAtomicCommit() {
		t.Fatal("expected HasActiveAtomicCommit=true while commits active")
	}

	// Idempotent double-call on end1 must not underflow or release end2.
	end1()
	end1()
	if !HasActiveAtomicCommit() {
		t.Fatal("expected HasActiveAtomicCommit=true while second commit still active")
	}

	MarkCommandCommitted()
	if !IsCommandCommitted() {
		t.Fatal("expected IsCommandCommitted=true after MarkCommandCommitted")
	}

	end2()
	if HasActiveAtomicCommit() {
		t.Fatal("expected HasActiveAtomicCommit=false after all commits end")
	}

	ResetCommandCommitted()
	if IsCommandCommitted() {
		t.Fatal("expected IsCommandCommitted=false after second reset")
	}
}
