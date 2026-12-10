package qwen

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
)

func TestAdapter_MatchAndFillDefaults_BlocksHostAndPortSpoofing(t *testing.T) {
	t.Parallel()

	var a Adapter
	if !a.Match("", "https://dashscope.aliyuncs.com/compatible-mode/v1") {
		t.Fatal("expected dashscope hostname to match qwen")
	}
	if a.Match("", "https://evil.example.com/?ref=dashscope") {
		t.Fatal("expected dashscope in query string not to match qwen")
	}

	cfg := &llm.Config{BaseURL: "https://evil.example.com/api.openai.com/v1"}
	a.FillDefaults(cfg)
	if cfg.BaseURL == localURL {
		t.Fatalf("expected path containing api.openai.com not to be rewritten to localURL")
	}
}
