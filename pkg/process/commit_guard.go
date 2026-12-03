package process

import (
	"sync"
	"sync/atomic"
)

var (
	activeAtomicCommits atomic.Int32
	commandCommitted    atomic.Bool
)

// BeginAtomicCommit marks that an atomic storage commit has crossed the point of no
// return and must be allowed to finish cleanly rather than being race-killed by the
// CLI command timeout hook (which would otherwise trigger premature storage shutdown).
// Callers must invoke the returned cleanup function via defer.
func BeginAtomicCommit() func() {
	activeAtomicCommits.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			activeAtomicCommits.Add(-1)
		})
	}
}

// HasActiveAtomicCommit reports whether any durable storage commit is currently in flight.
func HasActiveAtomicCommit() bool {
	return activeAtomicCommits.Load() > 0
}

// MarkCommandCommitted records that the current CLI command has durably persisted a
// mutation (or printed its committed success message), so post-commit cleanup and
// teardown must not turn a committed success into a timeout exit code.
func MarkCommandCommitted() {
	commandCommitted.Store(true)
}

// IsCommandCommitted reports whether the current CLI command has already committed.
func IsCommandCommitted() bool {
	return commandCommitted.Load()
}

// ResetCommandCommitted clears the committed flag at the start of a new CLI command
// execution in TimeoutHook.
func ResetCommandCommitted() {
	commandCommitted.Store(false)
}
