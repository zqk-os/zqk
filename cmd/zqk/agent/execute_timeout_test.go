package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestResolveExecuteLLMConfig_TimeoutPrecedence(t *testing.T) {
	brandEnv := zqkenv.LLMTimeout().Name()

	t.Run("explicit --timeout flag overrides env vars", func(t *testing.T) {
		t.Setenv(brandEnv, "240s")
		t.Setenv("LLM_TIMEOUT", "180")
		t.Setenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")

		cmd := NewExecuteCmd()
		if err := cmd.Flags().Set("timeout", "150s"); err != nil {
			t.Fatalf("set --timeout flag: %v", err)
		}

		cfg := resolveExecuteLLMConfig(context.Background(), cmd)
		if cfg.Timeout != 150*time.Second {
			t.Fatalf("Timeout = %v, want 150s", cfg.Timeout)
		}
		if cfg.TimeoutSource != llm.TimeoutSourceFlag {
			t.Fatalf("TimeoutSource = %q, want %q", cfg.TimeoutSource, llm.TimeoutSourceFlag)
		}
	})

	t.Run("ZQK_LLM_TIMEOUT overrides LLM_TIMEOUT when --timeout not set", func(t *testing.T) {
		t.Setenv(brandEnv, "3m")
		t.Setenv("LLM_TIMEOUT", "120")
		t.Setenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")

		cmd := NewExecuteCmd()
		cfg := resolveExecuteLLMConfig(context.Background(), cmd)
		if cfg.Timeout != 3*time.Minute {
			t.Fatalf("Timeout = %v, want 3m", cfg.Timeout)
		}
		if cfg.TimeoutSource != brandEnv {
			t.Fatalf("TimeoutSource = %q, want %q", cfg.TimeoutSource, brandEnv)
		}
	})

	t.Run("LLM_TIMEOUT integer seconds honored when --timeout and ZQK_LLM_TIMEOUT unset", func(t *testing.T) {
		t.Setenv(brandEnv, "")
		t.Setenv("LLM_TIMEOUT", "180")
		t.Setenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")

		cmd := NewExecuteCmd()
		cfg := resolveExecuteLLMConfig(context.Background(), cmd)
		if cfg.Timeout != 180*time.Second {
			t.Fatalf("Timeout = %v, want 180s", cfg.Timeout)
		}
		if cfg.TimeoutSource != llm.TimeoutSourceEnvGeneric {
			t.Fatalf("TimeoutSource = %q, want %q", cfg.TimeoutSource, llm.TimeoutSourceEnvGeneric)
		}
	})
}

func TestExecuteTimeoutErrorReporting(t *testing.T) {
	t.Parallel()

	t.Run("detects direct and wrapped deadline exceeded", func(t *testing.T) {
		t.Parallel()
		if !isExecuteTimeoutError(context.Background(), context.DeadlineExceeded) {
			t.Fatal("expected direct DeadlineExceeded to be detected")
		}
		if !isExecuteTimeoutError(context.Background(), fmt.Errorf("wrapped: %w", context.DeadlineExceeded)) {
			t.Fatal("expected wrapped DeadlineExceeded to be detected")
		}
		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		if !isExecuteTimeoutError(expiredCtx, errors.New("broken pipe")) {
			t.Fatal("expected expired context to be detected as timeout")
		}
		if isExecuteTimeoutError(context.Background(), errors.New("other error")) {
			t.Fatal("non-timeout error should not be classified as timeout")
		}
	})

	t.Run("writes clear timeout error to stderr when cobra errors are silenced", func(t *testing.T) {
		t.Parallel()
		cmd := NewExecuteCmd()
		cmd.SilenceErrors = true
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)

		timeoutErr := fmt.Errorf("agent execute timed out after 5s: %w", context.DeadlineExceeded)
		writeExecuteTimeoutStderr(cmd, timeoutErr)

		got := stderr.String()
		if !strings.Contains(got, "agent execute timed out after 5s") {
			t.Fatalf("expected timeout message on stderr, got %q", got)
		}
	})

	t.Run("does not duplicate stderr when cobra prints errors itself", func(t *testing.T) {
		t.Parallel()
		cmd := NewExecuteCmd()
		cmd.SilenceErrors = false
		var stderr bytes.Buffer
		cmd.SetErr(&stderr)

		writeExecuteTimeoutStderr(cmd, context.DeadlineExceeded)
		if stderr.Len() != 0 {
			t.Fatalf("expected no duplicate stderr output when SilenceErrors=false, got %q", stderr.String())
		}
	})
}
