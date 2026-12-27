// Package ossharnesstest serves a scripted OpenAI-compatible (and Ollama
// /api/tags) endpoint for open-source model harness tests.
package ossharnesstest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Model is one installed model advertised by the fake endpoint.
type Model struct {
	Name         string
	Capabilities []string
}

// ToolCall is a scripted assistant tool call.
type ToolCall struct {
	Name      string
	Arguments string
}

// Reply is one scripted chat completion. Empty ToolCalls yields a final text answer.
type Reply struct {
	Content   string
	ToolCalls []ToolCall
}

// ChatRequest records what the harness sent to /chat/completions.
type ChatRequest struct {
	Model     string
	MaxTokens int
	Messages  []map[string]any
	ToolNames []string
}

// Options configures a fake endpoint.
type Options struct {
	// Ollama serves /api/tags in addition to the OpenAI-compatible /v1 routes.
	Ollama bool
	Models []Model
	// BearerToken, when set, is required on every request.
	BearerToken string
	Replies     []Reply
}

// Endpoint is a running fake model server.
type Endpoint struct {
	*httptest.Server

	mu       sync.Mutex
	opts     Options
	next     int
	requests []ChatRequest
	warmups  int
}

// New starts a fake endpoint; callers must Close it.
func New(opts Options) *Endpoint {
	e := &Endpoint{opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", e.handleTags)
	mux.HandleFunc("/v1/models", e.handleModels)
	mux.HandleFunc("/v1/chat/completions", e.handleChat)
	e.Server = httptest.NewServer(mux)
	return e
}

// APIBaseURL is the OpenAI-compatible base URL (with /v1).
func (e *Endpoint) APIBaseURL() string { return e.URL + "/v1" }

// Requests returns the recorded non-warmup chat requests.
func (e *Endpoint) Requests() []ChatRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]ChatRequest(nil), e.requests...)
}

// Warmups reports how many one-token warm-up requests were served.
func (e *Endpoint) Warmups() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.warmups
}

func (e *Endpoint) authorized(w http.ResponseWriter, r *http.Request) bool {
	if e.opts.BearerToken == "" || r.Header.Get("Authorization") == "Bearer "+e.opts.BearerToken {
		return true
	}
	http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	return false
}

func (e *Endpoint) handleTags(w http.ResponseWriter, r *http.Request) {
	if !e.opts.Ollama {
		http.NotFound(w, r)
		return
	}
	if !e.authorized(w, r) {
		return
	}
	models := make([]map[string]any, 0, len(e.opts.Models))
	for _, m := range e.opts.Models {
		entry := map[string]any{"name": m.Name, "model": m.Name}
		if m.Capabilities != nil {
			entry["capabilities"] = m.Capabilities
		}
		models = append(models, entry)
	}
	writeJSON(w, map[string]any{"models": models})
}

func (e *Endpoint) handleModels(w http.ResponseWriter, r *http.Request) {
	if !e.authorized(w, r) {
		return
	}
	data := make([]map[string]any, 0, len(e.opts.Models))
	for _, m := range e.opts.Models {
		data = append(data, map[string]any{"id": m.Name, "object": "model"})
	}
	writeJSON(w, map[string]any{"object": "list", "data": data})
}

func (e *Endpoint) handleChat(w http.ResponseWriter, r *http.Request) {
	if !e.authorized(w, r) {
		return
	}
	var body struct {
		Model     string           `json:"model"`
		MaxTokens int              `json:"max_tokens"`
		Messages  []map[string]any `json:"messages"`
		Tools     []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
		return
	}
	if !e.hasModel(body.Model) {
		http.Error(w, `{"error":"model not found"}`, http.StatusNotFound)
		return
	}
	reply := e.record(body.Model, body.MaxTokens, body.Messages, toolNames(body.Tools))
	writeJSON(w, chatCompletion(reply))
}

func toolNames(tools []struct {
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	return names
}

func (e *Endpoint) hasModel(name string) bool {
	for _, m := range e.opts.Models {
		if strings.EqualFold(m.Name, name) {
			return true
		}
	}
	return false
}

func (e *Endpoint) record(model string, maxTokens int, messages []map[string]any, tools []string) Reply {
	e.mu.Lock()
	defer e.mu.Unlock()
	if maxTokens == 1 && len(tools) == 0 {
		e.warmups++
		return Reply{Content: "pong"}
	}
	e.requests = append(e.requests, ChatRequest{Model: model, MaxTokens: maxTokens, Messages: messages, ToolNames: tools})
	if e.next >= len(e.opts.Replies) {
		return Reply{Content: "done"}
	}
	reply := e.opts.Replies[e.next]
	e.next++
	return reply
}

func chatCompletion(reply Reply) map[string]any {
	message := map[string]any{"role": "assistant", "content": reply.Content}
	finish := "stop"
	if len(reply.ToolCalls) > 0 {
		calls := make([]map[string]any, 0, len(reply.ToolCalls))
		for i, tc := range reply.ToolCalls {
			calls = append(calls, map[string]any{
				"id":       "call_" + string(rune('a'+i)),
				"type":     "function",
				"function": map[string]any{"name": tc.Name, "arguments": tc.Arguments},
			})
		}
		message["tool_calls"] = calls
		finish = "tool_calls"
	}
	return map[string]any{
		"id":      "chatcmpl-fake",
		"object":  "chat.completion",
		"choices": []map[string]any{{"index": 0, "message": message, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
