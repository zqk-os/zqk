package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicClient_CompletionToolsStreamingAndCapabilities(t *testing.T) {
	t.Parallel()

	var seenPath, seenKey, seenVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenKey = r.Header.Get(anthropicAPIKeyHeader)
		seenVersion = r.Header.Get(anthropicVersionHeader)

		var req anthropicMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			events := []string{
				`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello "}}`,
				`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Claude!"}}`,
				`data: {"type":"message_stop"}`,
			}
			for _, ev := range events {
				_, _ = fmt.Fprintln(w, ev)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}

		if len(req.Tools) > 0 {
			resp := map[string]any{
				"id":          "msg_tool_1",
				"type":        "message",
				"role":        "assistant",
				"model":       req.Model,
				"stop_reason": "tool_use",
				"content": []map[string]any{
					{"type": "text", "text": "Checking files."},
					{"type": "tool_use", "id": "toolu_123", "name": req.Tools[0].Name, "input": map[string]any{"path": "README.md"}},
				},
				"usage": map[string]int{"input_tokens": 12, "output_tokens": 8},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		resp := map[string]any{
			"id":          "msg_1",
			"type":        "message",
			"role":        "assistant",
			"model":       req.Model,
			"stop_reason": "end_turn",
			"content": []map[string]any{
				{"type": "text", "text": "Anthropic OK"},
			},
			"usage": map[string]int{"input_tokens": 5, "output_tokens": 2},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := &Config{
		Provider:  AnthropicProviderID,
		BaseURL:   srv.URL,
		APIKey:    "sk-ant-test-key",
		ChatModel: "claude-sonnet-4-20250514",
	}
	client := NewAnthropicClient(context.Background(), cfg)

	// 1. Synchronous text completion
	out, err := client.GenerateCompletion(context.Background(), "Say OK", "Be concise")
	if err != nil {
		t.Fatalf("GenerateCompletion failed: %v", err)
	}
	if out != "Anthropic OK" {
		t.Fatalf("GenerateCompletion = %q, want %q", out, "Anthropic OK")
	}
	if seenPath != anthropicMessagesPath {
		t.Fatalf("path = %q, want %q", seenPath, anthropicMessagesPath)
	}
	if seenKey != "sk-ant-test-key" {
		t.Fatalf("x-api-key = %q, want %q", seenKey, "sk-ant-test-key")
	}
	if seenVersion != anthropicAPIVersion {
		t.Fatalf("anthropic-version = %q, want %q", seenVersion, anthropicAPIVersion)
	}

	// 2. Structured tool calling
	structured, err := client.GenerateStructuredCompletion(context.Background(),
		[]Message{{Role: "system", Content: "Use tools"}, {Role: "user", Content: "Read README"}},
		[]ToolDefinition{{Name: "read_file", Description: "Read a file", Parameters: map[string]any{"type": "object"}}},
	)
	if err != nil {
		t.Fatalf("GenerateStructuredCompletion failed: %v", err)
	}
	if len(structured.ToolCalls) != 1 || structured.ToolCalls[0].Name != "read_file" || structured.ToolCalls[0].ID != "toolu_123" {
		t.Fatalf("unexpected tool calls: %+v", structured.ToolCalls)
	}
	if structured.Usage.TotalTokens != 20 {
		t.Fatalf("expected 20 total tokens, got %+v", structured.Usage)
	}

	// 3. Streaming completion
	ch, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "Greet"}},
	})
	if err != nil {
		t.Fatalf("StreamChatCompletion failed: %v", err)
	}
	var streamed strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream chunk error: %v", chunk.Err)
		}
		streamed.WriteString(chunk.Delta)
	}
	if streamed.String() != "Hello Claude!" {
		t.Fatalf("streamed = %q, want %q", streamed.String(), "Hello Claude!")
	}

	// 4. Async submit-and-collect
	handle, err := client.SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "Greet async"}},
	})
	if err != nil {
		t.Fatalf("SubmitAsync failed: %v", err)
	}
	asyncRes, err := handle.Result(context.Background())
	if err != nil {
		t.Fatalf("handle.Result failed: %v", err)
	}
	if asyncRes.Content != "Hello Claude!" {
		t.Fatalf("async content = %q, want %q", asyncRes.Content, "Hello Claude!")
	}

	// 5. Capability checks: embeddings unsupported returns ErrCapabilityUnsupported
	if _, err := AsEmbedder(client); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsEmbedder(anthropic) = %v, want ErrCapabilityUnsupported", err)
	}
	if _, err := client.GenerateEmbedding(context.Background(), "hello"); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("GenerateEmbedding(anthropic) = %v, want ErrCapabilityUnsupported", err)
	}
	if _, err := AsTextCompleter(client); err != nil {
		t.Fatalf("AsTextCompleter(anthropic) unexpected error: %v", err)
	}
	if _, err := AsStreamCompleter(client); err != nil {
		t.Fatalf("AsStreamCompleter(anthropic) unexpected error: %v", err)
	}
}
