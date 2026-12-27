package ossharness

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/ossharness/ossharnesstest"
)

func ollamaFake(models ...ossharnesstest.Model) *ossharnesstest.Endpoint {
	return ossharnesstest.New(ossharnesstest.Options{Ollama: true, Models: models})
}

func targetFor(t *testing.T, p Provider, endpoint, model, apiKey string) Target {
	t.Helper()
	root, api, err := ResolveEndpoint(p, endpoint, "")
	if err != nil {
		t.Fatalf("ResolveEndpoint(%q): %v", endpoint, err)
	}
	return Target{Provider: p, Endpoint: root, APIBaseURL: api, Model: model, APIKey: apiKey}
}

func TestDiscover_OllamaSelectsFirstToolCapableModel(t *testing.T) {
	t.Parallel()
	fake := ollamaFake(
		ossharnesstest.Model{Name: "nomic-embed-text:latest", Capabilities: []string{"embedding"}},
		ossharnesstest.Model{Name: "llava:7b", Capabilities: []string{"completion", "vision"}},
		ossharnesstest.Model{Name: "qwen2.5-coder:7b", Capabilities: []string{"completion", "tools"}},
	)
	defer fake.Close()

	report, err := Discover(context.Background(), NewProber(2*time.Second), targetFor(t, ProviderOllama, fake.URL, "", ""), DiscoverOptions{Warm: true})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if report.Model != "qwen2.5-coder:7b" {
		t.Fatalf("selected model %q, want qwen2.5-coder:7b", report.Model)
	}
	if !report.Warmed || fake.Warmups() != 1 {
		t.Fatalf("warm-up not performed: warmed=%v warmups=%d", report.Warmed, fake.Warmups())
	}
	if len(report.Models) != 3 || report.APIBaseURL != fake.APIBaseURL() {
		t.Fatalf("unexpected report %+v", report)
	}
}

func TestDiscover_OpenAICompatibleExplicitModelWithAPIKey(t *testing.T) {
	t.Parallel()
	fake := ossharnesstest.New(ossharnesstest.Options{
		Models:      []ossharnesstest.Model{{Name: "Qwen/Qwen2.5-Coder-32B-Instruct"}, {Name: "deepseek-coder"}},
		BearerToken: "s3cret-token",
	})
	defer fake.Close()

	tgt := targetFor(t, ProviderOpenAICompatible, fake.URL, "deepseek-coder", "s3cret-token")
	report, err := Discover(context.Background(), NewProber(2*time.Second), tgt, DiscoverOptions{})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if report.Model != "deepseek-coder" || report.Warmed {
		t.Fatalf("unexpected report %+v", report)
	}

	tgt.APIKey = ""
	_, err = Discover(context.Background(), NewProber(2*time.Second), tgt, DiscoverOptions{})
	if !errors.Is(err, ErrEndpointUnauthorized) {
		t.Fatalf("missing key err = %v, want ErrEndpointUnauthorized", err)
	}
	if strings.Contains(err.Error(), "s3cret-token") {
		t.Fatalf("error leaks the API key: %v", err)
	}
}

func TestDiscover_FailClosed(t *testing.T) {
	t.Parallel()
	prober := NewProber(500 * time.Millisecond)

	dead := ollamaFake()
	deadURL := dead.URL
	dead.Close()
	_, err := Discover(context.Background(), prober, targetFor(t, ProviderOllama, deadURL, "", ""), DiscoverOptions{})
	if !errors.Is(err, ErrEndpointUnreachable) || !strings.Contains(err.Error(), "ollama serve") {
		t.Fatalf("dead endpoint err = %v, want ErrEndpointUnreachable with ollama serve hint", err)
	}

	empty := ollamaFake()
	defer empty.Close()
	_, err = Discover(context.Background(), prober, targetFor(t, ProviderOllama, empty.URL, "", ""), DiscoverOptions{})
	if !errors.Is(err, ErrNoModels) || !strings.Contains(err.Error(), "never downloads") {
		t.Fatalf("empty endpoint err = %v, want ErrNoModels", err)
	}

	fake := ollamaFake(
		ossharnesstest.Model{Name: "llama3:8b", Capabilities: []string{"completion", "tools"}},
		ossharnesstest.Model{Name: "gemma:2b", Capabilities: []string{"completion"}},
	)
	defer fake.Close()
	_, err = Discover(context.Background(), prober, targetFor(t, ProviderOllama, fake.URL, "mistral:7b", ""), DiscoverOptions{})
	if !errors.Is(err, ErrModelNotInstalled) || !strings.Contains(err.Error(), "llama3:8b") {
		t.Fatalf("missing model err = %v, want ErrModelNotInstalled listing installed models", err)
	}
	_, err = Discover(context.Background(), prober, targetFor(t, ProviderOllama, fake.URL, "gemma:2b", ""), DiscoverOptions{})
	if !errors.Is(err, ErrModelLacksTools) {
		t.Fatalf("non-tools model err = %v, want ErrModelLacksTools", err)
	}

	embedOnly := ollamaFake(ossharnesstest.Model{Name: "nomic-embed-text", Capabilities: []string{"embedding"}})
	defer embedOnly.Close()
	_, err = Discover(context.Background(), prober, targetFor(t, ProviderOllama, embedOnly.URL, "", ""), DiscoverOptions{})
	if !errors.Is(err, ErrModelLacksTools) {
		t.Fatalf("embedding-only err = %v, want ErrModelLacksTools", err)
	}
}

func TestDiscover_WarmupFailureFailsClosed(t *testing.T) {
	t.Parallel()
	fake := ollamaFake(ossharnesstest.Model{Name: "qwen2.5-coder:7b"})
	defer fake.Close()
	tgt := targetFor(t, ProviderOllama, fake.URL, "qwen2.5-coder:7b", "")
	tgt.APIBaseURL = fake.URL + "/missing/v1"
	_, err := Discover(context.Background(), NewProber(time.Second), tgt, DiscoverOptions{Warm: true})
	if !errors.Is(err, ErrWarmupFailed) {
		t.Fatalf("warm-up err = %v, want ErrWarmupFailed", err)
	}
}

func TestSelectModel_UnknownCapabilitiesAllowed(t *testing.T) {
	t.Parallel()
	got, err := SelectModel([]ModelInfo{{Name: "text-embedding-3"}, {Name: "local-coder"}}, "")
	if err != nil || got.Name != "local-coder" {
		t.Fatalf("SelectModel = %+v, %v; want local-coder (embedding names skipped by default)", got, err)
	}
	got, err = SelectModel([]ModelInfo{{Name: "Local-Coder"}}, "local-coder")
	if err != nil || got.Name != "Local-Coder" {
		t.Fatalf("case-insensitive select = %+v, %v", got, err)
	}
}
