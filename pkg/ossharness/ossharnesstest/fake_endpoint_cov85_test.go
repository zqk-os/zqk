package ossharnesstest

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const testToken = "sk-fake"

func startFake(t *testing.T, opts Options) *Endpoint {
	t.Helper()
	e := New(opts)
	t.Cleanup(e.Close)
	return e
}

func send(t *testing.T, method, url, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

func decodeInto(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
}

type chatResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}

func chat(t *testing.T, e *Endpoint, body string) chatResponse {
	t.Helper()
	status, raw := send(t, http.MethodPost, e.APIBaseURL()+"/chat/completions", "", body)
	if status != http.StatusOK {
		t.Fatalf("chat status = %d, body %s", status, raw)
	}
	var out chatResponse
	decodeInto(t, raw, &out)
	if len(out.Choices) != 1 {
		t.Fatalf("expected one choice, got %+v", out)
	}
	return out
}

func TestFakeEndpoint_OllamaTagsListModelsWithCapabilities(t *testing.T) {
	e := startFake(t, Options{Ollama: true, Models: []Model{
		{Name: "qwen2.5-coder:7b", Capabilities: []string{"completion", "tools"}},
		{Name: "gemma:2b"},
	}})
	status, raw := send(t, http.MethodGet, e.URL+"/api/tags", "", "")
	if status != http.StatusOK {
		t.Fatalf("tags status = %d", status)
	}
	var tags struct {
		Models []struct {
			Name         string   `json:"name"`
			Model        string   `json:"model"`
			Capabilities []string `json:"capabilities"`
		} `json:"models"`
	}
	decodeInto(t, raw, &tags)
	if len(tags.Models) != 2 || tags.Models[0].Model != "qwen2.5-coder:7b" {
		t.Fatalf("unexpected tags payload: %+v", tags)
	}
	if got := strings.Join(tags.Models[0].Capabilities, ","); got != "completion,tools" {
		t.Fatalf("capabilities = %q", got)
	}
	if tags.Models[1].Capabilities != nil {
		t.Fatalf("model without capabilities advertised %v", tags.Models[1].Capabilities)
	}
}

func TestFakeEndpoint_ModelsRouteListsOpenAIModels(t *testing.T) {
	e := startFake(t, Options{BearerToken: testToken, Models: []Model{{Name: "deepseek-coder"}}})
	status, raw := send(t, http.MethodGet, e.APIBaseURL()+"/models", testToken, "")
	if status != http.StatusOK {
		t.Fatalf("models status = %d", status)
	}
	var list struct {
		Object string `json:"object"`
		Data   []struct {
			ID     string `json:"id"`
			Object string `json:"object"`
		} `json:"data"`
	}
	decodeInto(t, raw, &list)
	if list.Object != "list" || len(list.Data) != 1 || list.Data[0].ID != "deepseek-coder" || list.Data[0].Object != "model" {
		t.Fatalf("unexpected models payload: %+v", list)
	}
}

func TestFakeEndpoint_RejectsUnservableRequests(t *testing.T) {
	plain := startFake(t, Options{Models: []Model{{Name: "m"}}})
	guarded := startFake(t, Options{Ollama: true, BearerToken: testToken, Models: []Model{{Name: "m"}}})
	cases := []struct {
		name, method, url, token, body string
		want                           int
	}{
		{"tags without ollama", http.MethodGet, plain.URL + "/api/tags", "", "", http.StatusNotFound},
		{"tags missing token", http.MethodGet, guarded.URL + "/api/tags", "", "", http.StatusUnauthorized},
		{"models wrong token", http.MethodGet, guarded.APIBaseURL() + "/models", "nope", "", http.StatusUnauthorized},
		{"chat missing token", http.MethodPost, guarded.APIBaseURL() + "/chat/completions", "", `{"model":"m"}`, http.StatusUnauthorized},
		{"chat bad json", http.MethodPost, plain.APIBaseURL() + "/chat/completions", "", `{`, http.StatusBadRequest},
		{"chat unknown model", http.MethodPost, plain.APIBaseURL() + "/chat/completions", "", `{"model":"other"}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := send(t, tc.method, tc.url, tc.token, tc.body)
			if status != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", status, tc.want, raw)
			}
		})
	}
	if n := len(plain.Requests()) + len(guarded.Requests()); n != 0 {
		t.Fatalf("rejected requests were recorded: %d", n)
	}
}

func TestFakeEndpoint_WarmupIsCountedNotRecorded(t *testing.T) {
	e := startFake(t, Options{Models: []Model{{Name: "Llama3:8B"}}})
	out := chat(t, e, `{"model":"llama3:8b","max_tokens":1,"messages":[{"role":"user","content":"ping"}]}`)
	if out.Choices[0].Message.Content != "pong" || out.Choices[0].FinishReason != "stop" {
		t.Fatalf("warm-up reply = %+v", out.Choices[0])
	}
	if e.Warmups() != 1 || len(e.Requests()) != 0 {
		t.Fatalf("warmups=%d requests=%d, want 1 and 0", e.Warmups(), len(e.Requests()))
	}
}

func TestFakeEndpoint_ScriptedRepliesThenDone(t *testing.T) {
	e := startFake(t, Options{Models: []Model{{Name: "m"}}, Replies: []Reply{
		{ToolCalls: []ToolCall{{Name: "zqk_whats_next", Arguments: `{}`}, {Name: "zqk_grep", Arguments: `{"q":"x"}`}}},
		{Content: "final answer"},
	}})
	body := `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":"go"}],"tools":[{"function":{"name":"zqk_grep"}}]}`
	first := chat(t, e, body).Choices[0]
	if first.FinishReason != "tool_calls" || len(first.Message.ToolCalls) != 2 {
		t.Fatalf("first reply = %+v", first)
	}
	if tc := first.Message.ToolCalls[1]; tc.ID != "call_b" || tc.Function.Name != "zqk_grep" || tc.Function.Arguments != `{"q":"x"}` {
		t.Fatalf("second tool call = %+v", tc)
	}
	if second := chat(t, e, body).Choices[0]; second.Message.Content != "final answer" || second.FinishReason != "stop" {
		t.Fatalf("second reply = %+v", second)
	}
	if third := chat(t, e, body).Choices[0]; third.Message.Content != "done" {
		t.Fatalf("exhausted script reply = %+v", third)
	}
	reqs := e.Requests()
	if len(reqs) != 3 || e.Warmups() != 0 {
		t.Fatalf("requests=%d warmups=%d, want 3 and 0", len(reqs), e.Warmups())
	}
	if r := reqs[0]; r.Model != "m" || r.MaxTokens != 64 || len(r.Messages) != 1 || strings.Join(r.ToolNames, ",") != "zqk_grep" {
		t.Fatalf("recorded request = %+v", r)
	}
}
