package cli_builders

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// CLISpec defines the configuration for a wrapped CLI tool execution.
type CLISpec struct {
	Name         string
	Command      string
	PathOverride string
	Timeout      time.Duration
}

// Execution represents the context and parameters for a CLI command run.
type Execution struct {
	Spec CLISpec
	Args []string
	Env  []string
	Dir  string

	// Captured outputs
	Stdout bytes.Buffer
	Stderr bytes.Buffer

	// Exit error or other execution error
	Err error
}

// RunnerFunc is the signature for executing a CLI command within the pipeline.
type RunnerFunc func(ctx context.Context, execCtx *Execution) error

// Interceptor defines a middleware for the CLI pipeline.
type Interceptor func(next RunnerFunc) RunnerFunc

// BaseRunner is the innermost function that actually executes the command via os/exec.
func BaseRunner(ctx context.Context, execCtx *Execution) error {
	if execCtx == nil {
		return fmt.Errorf("execution context is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmdPath := strings.TrimSpace(execCtx.Spec.Command)
	if strings.TrimSpace(execCtx.Spec.PathOverride) != "" {
		cmdPath = strings.TrimSpace(execCtx.Spec.PathOverride)
	}
	if err := strutil.ErrorOnBlank(cmdPath, "command is required"); err != nil {
		execCtx.Err = err
		return err
	}
	cmd := execwrap.CommandContext(ctx, cmdPath, execCtx.Args...)

	if len(execCtx.Env) > 0 {
		cmd.Env = execCtx.Env
	}
	if execCtx.Dir != "" {
		cmd.Dir = execCtx.Dir
	}

	cmd.Stdout = &execCtx.Stdout
	cmd.Stderr = &execCtx.Stderr

	execCtx.Err = cmd.Run()
	return execCtx.Err
}

func wrapValidatedStep(next RunnerFunc, run func(context.Context, *Execution, RunnerFunc) error) RunnerFunc {
	return func(ctx context.Context, execCtx *Execution) error {
		if execCtx == nil {
			return fmt.Errorf("execution context is nil")
		}
		if next == nil {
			return fmt.Errorf("next runner is nil")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		return run(ctx, execCtx, next)
	}
}

// ContextEnforcer applies the configured timeout from the CLISpec.
func ContextEnforcer() Interceptor {
	return func(next RunnerFunc) RunnerFunc {
		return wrapValidatedStep(next, func(ctx context.Context, execCtx *Execution, next RunnerFunc) error {
			if execCtx.Spec.Timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, execCtx.Spec.Timeout)
				defer cancel()
			}
			return next(ctx, execCtx)
		})
	}
}

// TelemetryInterceptor emits FluentEvents for CLI execution start, success, and failure.
func TelemetryInterceptor() Interceptor {
	return func(next RunnerFunc) RunnerFunc {
		return wrapValidatedStep(next, func(ctx context.Context, execCtx *Execution, next RunnerFunc) error {
			logger := logging.GetLoggerFromContext(ctx)
			start := time.Now()

			logging.FluentEvent(logger).
				Info("cli_exec_start").
				String("cli_command", execCtx.Spec.Command).
				Log()

			err := next(ctx, execCtx)
			duration := time.Since(start)

			exitCode := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					exitCode = exitErr.ExitCode()
				} else {
					exitCode = -1 // System or timeout error
				}

				logging.FluentEvent(logger).
					Error("cli_exec_failure", err).
					String("cli_command", execCtx.Spec.Command).
					Int("exit_code", exitCode).
					Int("latency_ms", int(duration.Milliseconds())).
					Log()
			} else {
				logging.FluentEvent(logger).
					Info("cli_exec_success").
					String("cli_command", execCtx.Spec.Command).
					Int("exit_code", 0).
					Int("latency_ms", int(duration.Milliseconds())).
					Log()
			}

			return err
		})
	}
}

// BuildPipeline chains interceptors together around the base runner.
func BuildPipeline(interceptors ...Interceptor) RunnerFunc {
	runner := BaseRunner
	for i := len(interceptors) - 1; i >= 0; i-- {
		if interceptors[i] == nil {
			continue
		}
		runner = interceptors[i](runner)
	}
	return runner
}
