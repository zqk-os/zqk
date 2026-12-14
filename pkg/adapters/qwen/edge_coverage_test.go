// BLI-1797207355113662000-79a83850 coverage elevation past 90%.
package qwen

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
)

func TestExtractHostnameAndHasURLPortEdges(t *testing.T) {
	t.Parallel()
	if extractHostname("") != "" {
		t.Fatal("empty host")
	}
	if extractHostname("127.0.0.1:11434") != "127.0.0.1" {
		t.Fatal("scheme-less host")
	}
	if extractHostname("http://[::1]:11434/") != "::1" && extractHostname("http://localhost:11434") != "localhost" {
		t.Fatal("parse host")
	}
	// url.Parse rejects some garbage; treat as empty hostname.
	if extractHostname("://") != "" {
		t.Fatal("invalid url")
	}

	if hasURLPort("", localPort) {
		t.Fatal("empty raw")
	}
	if !hasURLPort("127.0.0.1:11434", localPort) {
		t.Fatal("scheme-less port")
	}
	if hasURLPort("http://127.0.0.1:8080/v1", localPort) {
		t.Fatal("wrong port")
	}
	if hasURLPort("://", localPort) {
		t.Fatal("invalid port url")
	}
}

func TestFillDefaultsCloudPreservesAPIKey(t *testing.T) {
	t.Parallel()
	a := Adapter{}
	cfg := &llm.Config{
		BaseURL:    "https://dashscope.aliyuncs.com/compatible-mode/v1",
		ChatModel:  "already-set",
		EmbedModel: "already-embed",
		APIKey:     "secret",
	}
	a.FillDefaults(cfg)
	if cfg.ChatModel != "already-set" || cfg.EmbedModel != "already-embed" || cfg.APIKey != "secret" {
		t.Fatalf("should preserve: %+v", cfg)
	}
	role, ok := a.ClassifyModel("qwen2.5coder-instruct")
	if !ok || role != llm.ModelRoleCodeDraft {
		t.Fatalf("alt coder name: %q %v", role, ok)
	}
}
