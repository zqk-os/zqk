package agent

import (
	"context"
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
