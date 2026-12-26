package storage

import (
	"context"
	"time"
)

const streamSegmentWaitTimeout = 10 * time.Minute

type streamSegmentWaitOutcome int

const (
	streamSegmentWaitCompleted streamSegmentWaitOutcome = iota
	streamSegmentWaitTimedOut
	streamSegmentWaitCanceled
)

func awaitStreamSegmentWorkers(ctx context.Context, waitDone <-chan struct{}) (streamSegmentWaitOutcome, time.Duration) {
	waitTimer := time.NewTimer(streamSegmentWaitTimeout)
	defer waitTimer.Stop()
	select {
	case <-waitDone:
		return streamSegmentWaitCompleted, streamSegmentWaitTimeout
	case <-waitTimer.C:
		return streamSegmentWaitTimedOut, streamSegmentWaitTimeout
	case <-ctx.Done():
		return streamSegmentWaitCanceled, streamSegmentWaitTimeout
	}
}
