package storage

import (
	"context"
	"errors"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/process"
)

// defaultCommitGraceTimeout bounds how long an already-started durable commit
// may take after detaching from the caller's request deadline so deadlocked I/O
// cannot hang indefinitely.
const defaultCommitGraceTimeout = 30 * time.Second

// checkPreCommitContext verifies the caller's context has not already expired
// or been cancelled BEFORE starting any durable write. If expired, it returns a
// clear error stating that the write was not applied.
func checkPreCommitContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	err := ctx.Err()
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return errfmt.Errorf("command context cancelled before commit (write was not applied): %w", err)
	}
	return errfmt.Errorf("command deadline exceeded before commit (write was not applied): %w", err)
}

// detachCommitContext detaches an already-started durable commit (and its
// post-write index/projection/notification steps) from caller request
// cancellation while preserving all context values and enforcing a bounded
// commit grace timeout.
func detachCommitContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), defaultCommitGraceTimeout)
}

// withAtomicCommit checks ctx.Err() before starting durable writes, registers
// the active atomic commit with pkg/process, executes fn with a detached commit
// context, and records MarkCommandCommitted when fn returns nil.
func withAtomicCommit(ctx context.Context, fn func(context.Context) error) error {
	if err := checkPreCommitContext(ctx); err != nil {
		return err
	}
	endCommit := process.BeginAtomicCommit()
	commitCtx, cancelCommit := detachCommitContext(ctx)
	committed := false
	defer func() {
		cancelCommit()
		if committed {
			process.MarkCommandCommitted()
		}
		endCommit()
	}()
	if err := fn(commitCtx); err != nil {
		return err
	}
	committed = true
	return nil
}
