package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestChatResponderCursorPersistenceAndErrorSurfacing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	now := time.Date(2026, 12, 10, 17, 30, 0, 0, time.UTC)
	if err := saveChatResponderCursor(root, "conv-1", 42, now); err != nil {
		t.Fatalf("saveChatResponderCursor: %v", err)
	}
	cursors, err := loadChatResponderCursors(root)
	if err != nil {
		t.Fatalf("loadChatResponderCursors: %v", err)
	}
	if cur, ok := cursors["conv-1"]; !ok || cur.LastStep != 42 {
		t.Fatalf("expected conv-1 step=42, got %+v", cursors)
	}

	// Block the state file path with a directory to verify write errors are surfaced.
	badRoot := t.TempDir()
	stateFileAsDir := chatResponderStatePath(badRoot)
	if err := fileutil.EnsureDir(stateFileAsDir); err != nil {
		t.Fatal(err)
	}
	if err := saveChatResponderCursor(badRoot, "conv-1", 10, time.Time{}); err == nil {
		t.Fatalf("expected error when cursor state path is blocked by a directory")
	}
}

func TestRunChatResponder_HonorsDeliveryModeLogProjectScopeAndAdvancesCursor(t *testing.T) {
	projectRoot, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	tmp := t.TempDir()
	mockHome := filepath.Join(tmp, "home")
	otherProject := filepath.Join(tmp, "other-project")
	for _, d := range []string{mockHome, otherProject} {
		if err := fileutil.EnsureDir(d); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HOME", mockHome)
	t.Setenv(zqkenv.AGTranscriptPath().Key, "")
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_CHAT_MODEL", "")
	t.Setenv("LLM_MODEL", "")
	t.Setenv("LLM_API_KEY", "")

	// Enable agent_chat_channel.json with delivery_mode: log.
	if err := datacell.WriteAgentChatChannelConfig(projectRoot, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
	}); err != nil {
		t.Fatalf("WriteAgentChatChannelConfig: %v", err)
	}

	// Only another project's transcript exists -> must skip cleanly.
	otherConv := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv-other")
	otherLog := filepath.Join(otherConv, ".system_generated", "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(otherLog)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(otherConv, "metadata.json"), []byte(`{"workspace_path":"`+filepath.ToSlash(otherProject)+`"}`)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(otherLog, []byte(`{"step_index":1,"type":"USER_INPUT","content":"secret from other project"}`+"\n")); err != nil {
		t.Fatal(err)
	}

	out1, err := executeAgentCommand(t, projectRoot, provider, "chat-responder")
	if err != nil {
		t.Fatalf("runOnce (other project only): %v", err)
	}
	if !strings.Contains(out1, "No active Antigravity transcript found for project") {
		t.Errorf("expected project-scoped skip message, got: %q", out1)
	}

	// Now create a transcript for THIS project, but with NO LLM configured -> must skip cleanly.
	myConv := filepath.Join(mockHome, ".gemini", "antigravity-cli", "brain", "conv-mine")
	myLog := filepath.Join(myConv, ".system_generated", "logs", "transcript.jsonl")
	if err := fileutil.EnsureDir(filepath.Dir(myLog)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(myConv, "metadata.json"), []byte(`{"workspace_path":"`+filepath.ToSlash(projectRoot)+`"}`)); err != nil {
		t.Fatal(err)
	}
	nowTS := time.Now().UTC().Format(time.RFC3339)
	if err := fileutil.WriteSecureFile(myLog, []byte(`{"step_index":5,"timestamp":"`+nowTS+`","type":"USER_INPUT","content":"hello my project"}`+"\n")); err != nil {
		t.Fatal(err)
	}

	out2, err := executeAgentCommand(t, projectRoot, provider, "chat-responder")
	if err != nil {
		t.Fatalf("runOnce (no LLM configured): %v", err)
	}
	if !strings.Contains(out2, "No LLM configured for project") {
		t.Errorf("expected no-LLM skip message, got: %q", out2)
	}

	// Now configure a mock OpenAI-compatible HTTP server as LLM.
	var llmCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "Steward acknowledgement."}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_CHAT_MODEL", "test-model")
	t.Setenv("LLM_API_KEY", "test-key")

	// Tick 1: calls LLM once, honours delivery_mode=log (no host folder write), advances cursor to step 5.
	out3, err := executeAgentCommand(t, projectRoot, provider, "chat-responder")
	if err != nil {
		t.Fatalf("runOnce (tick 1): %v", err)
	}
	if !strings.Contains(out3, "delivery_mode=log") {
		t.Errorf("expected delivery_mode=log output, got: %q", out3)
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("expected 1 LLM call on tick 1, got %d", llmCalls.Load())
	}
	hostMsgDir := filepath.Join(myConv, ".system_generated", "messages")
	if _, statErr := fileutil.Stat(hostMsgDir); !fileutil.IsNotExist(statErr) {
		t.Fatalf("delivery_mode=log must not create or write into host messages dir %s", hostMsgDir)
	}

	// Tick 2: same transcript, no new messages -> must NOT call LLM again!
	out4, err := executeAgentCommand(t, projectRoot, provider, "chat-responder")
	if err != nil {
		t.Fatalf("runOnce (tick 2): %v", err)
	}
	if !strings.Contains(out4, "No new messages found") {
		t.Errorf("expected 'No new messages found' on tick 2, got: %q", out4)
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("expected cursor to prevent duplicate LLM call on tick 2, got %d calls", llmCalls.Load())
	}
}
