package validation

import (
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
)

func (av *AsyncValidator) setCallback(lockName, errMsg string, apply func()) {
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		lockName,
		lockLoggerSystem(),
		func() error {
			apply()
			return nil
		},
	); err != nil {
		logging.Fluent(av.logger).Error(errMsg, err).Log()
	}
}

// SetValidationFunc sets the validation function to use for object validation
// This allows the async validator to use the same validation logic as sync check
func (av *AsyncValidator) SetValidationFunc(fn ValidationFunc) {
	av.setCallback(LockNameAsyncValidatorSetValidationFunc, ErrMsgSetValFunc, func() {
		av.validationFunc = fn
	})
}

// SetResultCallback sets the callback function to be called when validation completes
// This allows writing output directly from the validation goroutine
func (av *AsyncValidator) SetResultCallback(callback ResultCallback) {
	av.setCallback(LockNameAsyncValidatorSetResultCallback, ErrMsgSetResCallback, func() {
		av.resultCallback = callback
	})
}

// SetEventCallback sets the callback for emitting coordinator events
// This enables metrics, logs, and failures to be captured via the coordinator framework
// The callback is called from validation goroutines, so it must be thread-safe and non-blocking
func (av *AsyncValidator) SetEventCallback(callback ValidationEventCallback) {
	av.setCallback(LockNameAsyncValidatorSetEventCallback, ErrMsgSetEvCallback, func() {
		av.eventCallback = callback
	})
}

// SetQueueEmptyCallback sets a callback that fires when the queue becomes empty
// This allows immediate completion detection without waiting for ticker updates
// The callback is called from worker goroutines, so it must be thread-safe and non-blocking
func (av *AsyncValidator) SetQueueEmptyCallback(callback func()) {
	av.setCallback(LockNameAsyncValidatorSetQueueEmptyCallback, ErrMsgSetQEmptyCallback, func() {
		av.queueEmptyCallback = callback
	})
}
