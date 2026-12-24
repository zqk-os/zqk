package context

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

const emptyPipelineValue = ""

// ProcessingResult represents the result of processing a context through the pipeline
type ProcessingResult struct {
	// State is the final state reached
	State ContextState

	// Results contains results from all listeners (map of listener name -> result)
	Results map[string]any

	// Errors contains errors from listeners (map of listener name -> error)
	Errors map[string]error

	// FinalResult is the final result after all processing (if any listener returned a result)
	FinalResult any

	// FinalError is the final error if processing failed
	FinalError error

	// Duration is how long the processing took
	Duration time.Duration
}

// ProcessableContext is an interface for context objects that can be processed through the pipeline
type ProcessableContext interface {
	// GetState returns the current state of the context
	GetState() ContextState

	// SetState sets the state of the context
	SetState(state ContextState)

	// GetContext returns the Go context.Context for cancellation/timeout
	GetContext() context.Context
}

// ProcessContext processes a context object through the listener pipeline
// It triggers listeners based on the context's state and processes them asynchronously
// Returns a channel that will receive the final ProcessingResult when complete
func ProcessContext(ctxObj ProcessableContext) <-chan *ProcessingResult {
	resultChan := make(chan *ProcessingResult, 1)

	goroutinelabels.NewGoroutine("context_pipeline_processor", "processing context through listener pipeline").
		WithCleanup(func() {
			close(resultChan)
		}).
		StartWithContext(ctxObj.GetContext(), func(ctx context.Context) error {
			result := runContextPipeline(ctx, ctxObj)
			select {
			case resultChan <- result:
			case <-ctx.Done():
				// Context cancelled, skip sending result
			}
			return nil
		})

	return resultChan
}

func runContextPipeline(ctx context.Context, ctxObj ProcessableContext) *ProcessingResult {
	startTime := time.Now()
	result := &ProcessingResult{
		Results: make(map[string]any),
		Errors:  make(map[string]error),
	}
	defer func() {
		result.Duration = time.Since(startTime)
		result.State = ctxObj.GetState()
	}()

	listeners := GetListeners(ctxObj.GetState())
	if len(listeners) == 0 {
		ctxObj.SetState(StateCompleted)
		return result
	}

	ctxObj.SetState(StateProcessing)
	syncListeners, asyncListeners := partitionListeners(listeners)

	if !runSyncListeners(ctx, ctxObj, syncListeners, result) {
		return result
	}
	if !runAsyncListeners(ctx, ctxObj, asyncListeners, result) {
		return result
	}

	ctxObj.SetState(StateCompleted)
	return result
}

func partitionListeners(listeners []registeredListener) ([]registeredListener, []registeredListener) {
	syncListeners := make([]registeredListener, 0)
	asyncListeners := make([]registeredListener, 0)
	for _, reg := range listeners {
		if reg.config.Async {
			asyncListeners = append(asyncListeners, reg)
		} else {
			syncListeners = append(syncListeners, reg)
		}
	}
	return syncListeners, asyncListeners
}

func runSyncListeners(
	ctx context.Context,
	ctxObj ProcessableContext,
	syncListeners []registeredListener,
	result *ProcessingResult,
) bool {
	for _, reg := range syncListeners {
		select {
		case <-ctx.Done():
			ctxObj.SetState(StateCancelled)
			result.FinalError = ctx.Err()
			return false
		default:
		}

		res, err := executeListener(ctx, reg, ctxObj)
		if reg.config.Name == emptyPipelineValue {
			continue
		}
		if err != nil {
			result.Errors[reg.config.Name] = err
			if reg.config.Required {
				ctxObj.SetState(StateFailed)
				result.FinalError = errfmt.Errorf("required listener %s failed: %w", reg.config.Name, err)
				return false
			}
			continue
		}
		result.Results[reg.config.Name] = res
		if res != nil {
			result.FinalResult = res
		}
	}
	return true
}

func runAsyncListeners(
	ctx context.Context,
	ctxObj ProcessableContext,
	asyncListeners []registeredListener,
	result *ProcessingResult,
) bool {
	if len(asyncListeners) == 0 {
		return true
	}

	var wg sync.WaitGroup
	asyncResults := make(chan listenerResult, len(asyncListeners))
	for _, reg := range asyncListeners {
		startAsyncListener(ctx, &wg, reg, ctxObj, asyncResults)
	}

	goroutinelabels.NewGoroutine("context_listener_collector", "collecting async listener results").
		WithCleanup(func() {
			close(asyncResults)
		}).
		StartWithContext(ctx, func(_ context.Context) error {
			// WaitGroup.Wait() can't be cancelled, but we check context in the select below
			wg.Wait()
			return nil
		})

	return collectAsyncResults(ctxObj, asyncListeners, asyncResults, result)
}

func startAsyncListener(
	ctx context.Context,
	wg *sync.WaitGroup,
	reg registeredListener,
	ctxObj ProcessableContext,
	asyncResults chan<- listenerResult,
) {
	listenerCtx := ctx
	runner := goroutinelabels.NewGoroutine(
		fmt.Sprintf("context_listener_%s", reg.config.Name),
		fmt.Sprintf("executing listener %s", reg.config.Name),
	).WithWaitGroup(wg)

	if reg.config.Timeout > 0 {
		var cancel context.CancelFunc
		listenerCtx, cancel = context.WithTimeout(ctx, reg.config.Timeout)
		runner = runner.WithCleanup(func() {
			cancel()
		})
	}

	runner.StartWithContext(listenerCtx, func(runCtx context.Context) error {
		res, err := executeListener(runCtx, reg, ctxObj)
		select {
		case asyncResults <- listenerResult{
			name:   reg.config.Name,
			result: res,
			err:    err,
		}:
		case <-runCtx.Done():
			// Context cancelled, skip sending result
		}
		return nil
	})
}

func collectAsyncResults(
	ctxObj ProcessableContext,
	asyncListeners []registeredListener,
	asyncResults <-chan listenerResult,
	result *ProcessingResult,
) bool {
	for asyncResult := range asyncResults {
		if asyncResult.name == emptyPipelineValue {
			continue
		}
		if asyncResult.err != nil {
			result.Errors[asyncResult.name] = asyncResult.err
			if isRequiredListener(asyncListeners, asyncResult.name) {
				ctxObj.SetState(StateFailed)
				result.FinalError = errfmt.Errorf("required async listener %s failed: %w", asyncResult.name, asyncResult.err)
				return false
			}
			continue
		}
		result.Results[asyncResult.name] = asyncResult.result
		if asyncResult.result != nil {
			result.FinalResult = asyncResult.result
		}
	}
	return true
}

func isRequiredListener(listeners []registeredListener, name string) bool {
	for _, reg := range listeners {
		if reg.config.Name == name && reg.config.Required {
			return true
		}
	}
	return false
}

type listenerResult struct {
	name   string
	result any
	err    error
}

func executeListener(ctx context.Context, reg registeredListener, ctxObj any) (any, error) {
	// Check for cancellation
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	// Execute the listener
	return reg.listener(ctx, ctxObj)
}

// WaitForResult waits for a processing result with an optional timeout
func WaitForResult(resultChan <-chan *ProcessingResult, timeout time.Duration) (*ProcessingResult, error) {
	if timeout > 0 {
		waitTimer := time.NewTimer(timeout)
		defer waitTimer.Stop()
		select {
		case result := <-resultChan:
			return result, nil
		case <-waitTimer.C:
			return nil, errfmt.Errorf("timeout waiting for processing result")
		}
	}

	result := <-resultChan
	return result, nil
}
