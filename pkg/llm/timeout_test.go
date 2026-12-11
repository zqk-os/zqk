package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/telemetry"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestParseTimeoutDuration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		want   time.Duration
		wantOK bool
	}{
		{name: "integer seconds", input: "180", want: 180 * time.Second, wantOK: true},
		{name: "duration seconds", input: "150s", want: 150 * time.Second, wantOK: true},
		{name: "duration minutes", input: "3m", want: 3 * time.Minute, wantOK: true},
		{name: "duration composite", input: "2m30s", want: 150 * time.Second, wantOK: true},
		{name: "whitespace trimmed", input: "  45s  ", want: 45 * time.Second, wantOK: true},
		{name: "empty", input: "", want: 0, wantOK: false},
		{name: "zero integer", input: "0", want: 0, wantOK: false},
		{name: "negative integer", input: "-10", want: 0, wantOK: false},
		{name: "zero duration", input: "0s", want: 0, wantOK: false},
		{name: "invalid string", input: "not-a-duration", want: 0, wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseTimeoutDuration(tc.input)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("ParseTimeoutDuration(%q) = (%v, %v), want (%v, %v)", tc.input, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestResolveTimeout_Precedence(t *testing.T) {
	brandEnv := zqkenv.LLMTimeout().Name()

	t.Run("flag wins over all env vars", func(t *testing.T) {
		t.Setenv(brandEnv, "240s")
		t.Setenv(TimeoutSourceEnvGeneric, "180")

		d, src := ResolveTimeout(150*time.Second, true, "http://127.0.0.1:11434/v1")
		if d != 150*time.Second || src != TimeoutSourceFlag {
			t.Fatalf("got (%v, %q), want (150s, %q)", d, src, TimeoutSourceFlag)
		}
	})

	t.Run("brand env wins over generic env with duration string", func(t *testing.T) {
		t.Setenv(brandEnv, "150s")
		t.Setenv(TimeoutSourceEnvGeneric, "180")

		d, src := ResolveTimeout(0, false, "http://127.0.0.1:11434/v1")
		if d != 150*time.Second || src != brandEnv {
			t.Fatalf("got (%v, %q), want (150s, %q)", d, src, brandEnv)
		}
	})

	t.Run("generic LLM_TIMEOUT integer seconds", func(t *testing.T) {
		t.Setenv(brandEnv, "")
		t.Setenv(TimeoutSourceEnvGeneric, "180")

		d, src := ResolveTimeout(0, false, "http://127.0.0.1:11434/v1")
		if d != 180*time.Second || src != TimeoutSourceEnvGeneric {
			t.Fatalf("got (%v, %q), want (180s, %q)", d, src, TimeoutSourceEnvGeneric)
		}
	})

	t.Run("generic LLM_TIMEOUT duration string", func(t *testing.T) {
		t.Setenv(brandEnv, "")
		t.Setenv(TimeoutSourceEnvGeneric, "3m")

		d, src := ResolveTimeout(0, false, "https://api.example.com/v1")
		if d != 3*time.Minute || src != TimeoutSourceEnvGeneric {
			t.Fatalf("got (%v, %q), want (3m, %q)", d, src, TimeoutSourceEnvGeneric)
		}
	})

	t.Run("local loopback default is 180s", func(t *testing.T) {
		t.Setenv(brandEnv, "")
		t.Setenv(TimeoutSourceEnvGeneric, "")

		d, src := ResolveTimeout(0, false, "http://127.0.0.1:11434/v1")
		if d != DefaultLocalLLMTimeout || src != TimeoutSourceDefaultLocal {
			t.Fatalf("got (%v, %q), want (%v, %q)", d, src, DefaultLocalLLMTimeout, TimeoutSourceDefaultLocal)
		}
	})

	t.Run("remote default is 300s", func(t *testing.T) {
		t.Setenv(brandEnv, "")
		t.Setenv(TimeoutSourceEnvGeneric, "")

		d, src := ResolveTimeout(0, false, "https://api.example.com/v1")
		if d != DefaultLLMTimeout || src != TimeoutSourceDefault {
			t.Fatalf("got (%v, %q), want (%v, %q)", d, src, DefaultLLMTimeout, TimeoutSourceDefault)
		}
	})
}

func TestOpenAIClient_SlowServerRespectsTimeoutAndReportsActionableError(t *testing.T) {
	t.Parallel()

	const (
		serverDelay    = 120 * time.Millisecond
		generousBudget = 600 * time.Millisecond
		tightBudget    = 35 * time.Millisecond
		testProvider   = "local-openai"
		testModel      = "test-coder:7b"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(serverDelay):
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "slow-ok",
					},
				},
			},
		})
	}))
	defer srv.Close()

	t.Run("succeeds when configured timeout exceeds server latency", func(t *testing.T) {
		mgr := telemetry.NewManager()
		hook := telemetry.NewInMemoryHook(32)
		mgr.RegisterHook(hook)

		cfg := &Config{
			Provider:      testProvider,
			BaseURL:       srv.URL,
			APIKey:        "test-key",
			ChatModel:     testModel,
			Timeout:       generousBudget,
			TimeoutSource: TimeoutSourceEnvGeneric,
		}
		primary := NewOpenAIClient(context.Background(), cfg)
		client := NewResilientClient(primary, nil, cfg.Timeout).
			WithMetadata(cfg.Provider, cfg.ChatModel, cfg.TimeoutSource).
			WithTelemetryManager(mgr)

		resp, err := client.GenerateStructuredCompletion(context.Background(), []Message{{Role: "user", Content: "ping"}}, nil)
		if err != nil {
			t.Fatalf("expected slow response within budget to succeed, got error: %v", err)
		}
		if resp.Content != "slow-ok" {
			t.Fatalf("response content = %q, want %q", resp.Content, "slow-ok")
		}

		records := hook.GetRecentMetrics()
		var sawLatency bool
		for _, rec := range records {
			if rec.Name == MetricLLMLatencyMs {
				sawLatency = true
				if rec.Tags[metricTagProvider] != testProvider {
					t.Errorf("provider tag = %q, want %q", rec.Tags[metricTagProvider], testProvider)
				}
				if rec.Tags[metricTagModel] != testModel {
					t.Errorf("model tag = %q, want %q", rec.Tags[metricTagModel], testModel)
				}
				if rec.Tags[metricTagOutcome] != metricOutcomeSuccess {
					t.Errorf("outcome tag = %q, want %q", rec.Tags[metricTagOutcome], metricOutcomeSuccess)
				}
				if rec.Value < 0 {
					t.Errorf("latency value = %v, want >= 0", rec.Value)
				}
			}
			if rec.Name == MetricLLMTimeoutsTotal {
				t.Errorf("unexpected timeout metric recorded on successful call")
			}
		}
		if !sawLatency {
			t.Fatalf("expected %s metric to be recorded, got %d metrics", MetricLLMLatencyMs, len(records))
		}
	})

	t.Run("fails with actionable deadline error and records timeout metric when exceeded", func(t *testing.T) {
		mgr := telemetry.NewManager()
		hook := telemetry.NewInMemoryHook(32)
		mgr.RegisterHook(hook)

		cfg := &Config{
			Provider:      testProvider,
			BaseURL:       srv.URL,
			APIKey:        "test-key",
			ChatModel:     testModel,
			Timeout:       tightBudget,
			TimeoutSource: TimeoutSourceFlag,
		}
		primary := NewOpenAIClient(context.Background(), cfg)
		client := NewResilientClient(primary, nil, cfg.Timeout).
			WithMetadata(cfg.Provider, cfg.ChatModel, cfg.TimeoutSource).
			WithTelemetryManager(mgr)

		_, err := client.GenerateStructuredCompletion(context.Background(), []Message{{Role: "user", Content: "ping"}}, nil)
		if err == nil {
			t.Fatal("expected deadline error, got nil")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected errors.Is(err, context.DeadlineExceeded), got: %v", err)
		}
		msg := err.Error()
		wantFragment := "generation deadline 35ms (from --timeout) exceeded"
		if !strings.Contains(msg, wantFragment) {
			t.Errorf("error %q missing %q", msg, wantFragment)
		}
		if !strings.Contains(msg, zqkenv.LLMTimeout().Name()) {
			t.Errorf("error %q missing env hint %q", msg, zqkenv.LLMTimeout().Name())
		}

		records := hook.GetRecentMetrics()
		var sawLatency, sawTimeout bool
		for _, rec := range records {
			switch rec.Name {
			case MetricLLMLatencyMs:
				sawLatency = true
				if rec.Tags[metricTagOutcome] != metricOutcomeTimeout {
					t.Errorf("latency outcome tag = %q, want %q", rec.Tags[metricTagOutcome], metricOutcomeTimeout)
				}
			case MetricLLMTimeoutsTotal:
				sawTimeout = true
				if rec.Tags[metricTagProvider] != testProvider || rec.Tags[metricTagModel] != testModel {
					t.Errorf("timeout tags = %+v, want provider=%q model=%q", rec.Tags, testProvider, testModel)
				}
				if rec.Tags[metricTagTimeoutSource] != TimeoutSourceFlag {
					t.Errorf("timeout_source tag = %q, want %q", rec.Tags[metricTagTimeoutSource], TimeoutSourceFlag)
				}
			}
		}
		if !sawLatency || !sawTimeout {
			t.Fatalf("expected both latency (%v) and timeout (%v) metrics, got %+v", sawLatency, sawTimeout, records)
		}
	})
}

func TestResilientClient_ParentContextCanceledSurfacesCauseNotGenerationDeadline_GH2733(t *testing.T) {
	t.Parallel()

	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer func() {
		close(done)
		srv.Close()
	}()

	cfg := &Config{
		Provider:      "local-openai",
		BaseURL:       srv.URL,
		APIKey:        "test-key",
		ChatModel:     "test-model",
		Timeout:       15 * time.Minute,
		TimeoutSource: TimeoutSourceDefaultLocal,
	}
	primary := NewOpenAIClient(context.Background(), cfg)
	client := NewResilientClient(primary, nil, cfg.Timeout).
		WithMetadata(cfg.Provider, cfg.ChatModel, cfg.TimeoutSource)
	client.SetAllowMockFallback(false)

	parentCtx, cancelCause := context.WithCancelCause(context.Background())
	idleErr := errors.New("idle watchdog deadline 10s exceeded for zqk ops level-up; set --timeout or configure idle_shutdown_duration in config/command_timeouts.yaml")
	timer := time.AfterFunc(30*time.Millisecond, func() {
		cancelCause(idleErr)
	})
	defer timer.Stop()

	_, err := client.GenerateCompletion(parentCtx, "evaluate", "system")
	if err == nil {
		t.Fatal("expected error when parent context is canceled by idle watchdog")
	}
	if !strings.Contains(err.Error(), "idle watchdog deadline 10s exceeded") {
		t.Fatalf("expected idle watchdog cause to surface verbatim, got: %v", err)
	}
	if strings.Contains(err.Error(), "generation deadline 15m0s") {
		t.Fatalf("must not relabel parent context cancellation as LLM generation deadline, got: %v", err)
	}
}

func TestOpenAIClient_EmptyContentReturnsActionableError_GH2733(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"finish_reason": "length",
					"message": map[string]any{
						"content":   "",
						"reasoning": "long chain of thought...",
					},
				},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{
		Provider:  "local-openai",
		BaseURL:   srv.URL,
		APIKey:    "test-key",
		ChatModel: "reasoning-model",
		Timeout:   5 * time.Second,
	}
	client := NewOpenAIClient(context.Background(), cfg)
	_, err := client.GenerateCompletion(context.Background(), "hello", "sys")
	if err == nil {
		t.Fatal("expected error for empty content response")
	}
	if !strings.Contains(err.Error(), "finish_reason=length") || !strings.Contains(err.Error(), "reasoning") {
		t.Fatalf("expected actionable empty-content error mentioning finish_reason=length and reasoning, got: %v", err)
	}
}
