package mcp

import (
	"context"
	"runtime/debug"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func appendParallelExecError(mu *sync.Mutex, lockName string, errs *[]error, err error) {
	withWave4SystemLock(mu, lockName, func() {
		*errs = append(*errs, err)
	})
}

func firstParallelExecError(mu *sync.Mutex, lockName string, errs *[]error) error {
	var firstErr error
	withWave4SystemLock(mu, lockName, func() {
		if len(*errs) > 0 {
			firstErr = (*errs)[0]
		}
	})
	return firstErr
}

func allParallelExecErrors(mu *sync.Mutex, lockName string, errs *[]error) []error {
	var out []error
	withWave4SystemLock(mu, lockName, func() {
		out = *errs
	})
	return out
}

// ParallelExecutor executes multiple functions in parallel and waits for all to complete
// Returns the first error encountered, if any
type ParallelExecutor struct {
	wg     sync.WaitGroup
	mu     sync.Mutex
	errors []error
}

// NewParallelExecutor creates a new parallel executor
func NewParallelExecutor() *ParallelExecutor {
	return &ParallelExecutor{
		errors: make([]error, 0),
	}
}

// Execute runs a function in parallel with panic recovery
func (pe *ParallelExecutor) Execute(fn func() error) {
	goroutinelabels.NewGoroutine("parallel_executor", "executing function in parallel executor").
		WithWaitGroup(&pe.wg).
		WithPanicHandler(func(r any) {
			stackTrace := string(debug.Stack())
			panicErr := errfmt.Errorf("panic in parallel executor: %v\n\nStack trace:\n%s", r, stackTrace)
			appendParallelExecError(&pe.mu, LockNameParallelExecutorPanic, &pe.errors, panicErr)
		}).
		WithErrorHandler(func(err error) {
			appendParallelExecError(&pe.mu, LockNameParallelExecutorError, &pe.errors, err)
		}).
		Start(func() error {
			return fn()
		})
}

// Wait waits for all parallel operations to complete and returns the first error
func (pe *ParallelExecutor) Wait() error {
	pe.wg.Wait()
	return firstParallelExecError(&pe.mu, LockNameParallelExecutorWait, &pe.errors)
}

// AllErrors returns all errors encountered during parallel execution
func (pe *ParallelExecutor) AllErrors() []error {
	return allParallelExecErrors(&pe.mu, LockNameParallelExecutorAllErrors, &pe.errors)
}

// ParallelExecutorWithContext executes multiple functions in parallel with context cancellation
type ParallelExecutorWithContext struct {
	ctx    context.Context
	wg     sync.WaitGroup
	mu     sync.Mutex
	errors []error
}

// NewParallelExecutorWithContext creates a new parallel executor with context
func NewParallelExecutorWithContext(ctx context.Context) *ParallelExecutorWithContext {
	return &ParallelExecutorWithContext{
		ctx:    ctx,
		errors: make([]error, 0),
	}
}

// Execute runs a function in parallel, respecting context cancellation, with panic recovery
func (pec *ParallelExecutorWithContext) Execute(fn func(context.Context) error) {
	goroutinelabels.NewGoroutine("parallel_executor", "executing function in parallel executor").
		WithWaitGroup(&pec.wg).
		WithPanicHandler(func(r any) {
			stackTrace := string(debug.Stack())
			panicErr := errfmt.Errorf("panic in parallel executor with context: %v\n\nStack trace:\n%s", r, stackTrace)
			appendParallelExecError(&pec.mu, LockNameParallelExecutorCtxPanic, &pec.errors, panicErr)
		}).
		StartSimple(func() {
			if err := fn(pec.ctx); err != nil {
				appendParallelExecError(&pec.mu, LockNameParallelExecutorCtxError, &pec.errors, err)
			}
		})
}

// Wait waits for all parallel operations to complete and returns the first error
func (pec *ParallelExecutorWithContext) Wait() error {
	pec.wg.Wait()
	return firstParallelExecError(&pec.mu, LockNameParallelExecutorCtxWait, &pec.errors)
}

// AllErrors returns all errors encountered during parallel execution
func (pec *ParallelExecutorWithContext) AllErrors() []error {
	return allParallelExecErrors(&pec.mu, LockNameParallelExecutorCtxAllErrors, &pec.errors)
}

// AsyncResult represents the result of an async operation
type AsyncResult[T any] struct {
	Value T
	Error error
}

// ExecuteAsync runs a function asynchronously and returns a channel for the result
func ExecuteAsync[T any](fn func() (T, error)) <-chan AsyncResult[T] {
	resultChan := make(chan AsyncResult[T], 1)
	goroutinelabels.NewGoroutine("async_executor", "executing async function").
		WithCleanup(func() {
			close(resultChan)
		}).
		StartSimple(func() {
			value, err := fn()
			resultChan <- AsyncResult[T]{Value: value, Error: err}
		})
	return resultChan
}

// ExecuteAsyncWithContext runs a function asynchronously with context and returns a channel for the result
func ExecuteAsyncWithContext[T any](ctx context.Context, fn func(context.Context) (T, error)) <-chan AsyncResult[T] {
	resultChan := make(chan AsyncResult[T], 1)
	goroutinelabels.NewGoroutine("async_executor_with_context", "executing async function with context").
		WithCleanup(func() {
			close(resultChan)
		}).
		StartWithContext(ctx, func(ctx context.Context) error {
			value, err := fn(ctx)
			resultChan <- AsyncResult[T]{Value: value, Error: err}
			return nil
		})
	return resultChan
}
