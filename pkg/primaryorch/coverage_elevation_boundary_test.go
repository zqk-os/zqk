package primaryorch

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func wakeClaudeAgentFeedForTest(root string, req WakeRequest) (WakeResult, error) {
	return (ClaudeCodeAdapter{}).Wake(
		context.Background(),
		root,
		Binding{
			AgentID:      "claude-seat-1",
			Adapter:      AdapterClaudeCode,
			DispatchMode: ClaudeDispatchModeAgentFeed,
			SessionID:    "sess-meta-1",
		},
		req,
	)
}

func TestClaudeCodeAdapter_BlankMessageAndChannelMetadata(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfg := datacell.DefaultAgentChatChannelConfig()
	cfg.Enabled = true
	cfg.FeedID = "AGF-claude-feed-01"
	cfg.ContractSchemaVersion = "1.2"
	if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
		t.Fatalf("write chat channel config: %v", err)
	}

	res, err := wakeClaudeAgentFeedForTest(root, WakeRequest{
		TaskID:  "TASK-901",
		Persona: PersonaTPM,
		Message: "   ",
	})
	if err != nil {
		t.Fatalf("ClaudeCodeAdapter.Wake failed: %v", err)
	}

	eventPath := strings.TrimPrefix(res.DeliveredTo, claudeDeliveredAgentFeedPrefix)
	raw, err := fileutil.ReadFile(eventPath)
	if err != nil {
		t.Fatalf("read event jsonl: %v", err)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &ev); err != nil {
		t.Fatalf("unmarshal event jsonl: %v", err)
	}
	if got := ev[objects.FieldKeyContractSchemaVersion]; got != "1.2" {
		t.Fatalf("contract_schema_version = %v, want 1.2", got)
	}
	if got := ev[claudeFeedFieldFeedID]; got != "AGF-claude-feed-01" {
		t.Fatalf("feed_id = %v, want AGF-claude-feed-01", got)
	}
	msg, _ := ev[claudeFeedFieldMessage].(string)
	if !strings.Contains(msg, "TASK-901") || !strings.Contains(msg, "persona=tpm") {
		t.Fatalf("composed message = %q, want TASK-901 and persona=tpm", msg)
	}
}

func TestClaudeCodeAdapter_AgentFeedErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("corrupt channel config returns error", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		cfgPath := datacell.AgentChatChannelConfigPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
			t.Fatalf("ensure config dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(cfgPath, []byte("{invalid-json")); err != nil {
			t.Fatalf("write corrupt config: %v", err)
		}

		_, err := wakeClaudeAgentFeedForTest(root, WakeRequest{Message: "check"})
		if err == nil || !strings.Contains(err.Error(), "claude_code agent_feed config") {
			t.Fatalf("Wake error = %v, want claude_code agent_feed config error", err)
		}
	})

	t.Run("mkdir failure when events parent is regular file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		blocker := filepath.Join(root, "blocked-parent")
		if err := fileutil.WriteStandardFile(blocker, []byte("file-not-dir")); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		cfg := datacell.DefaultAgentChatChannelConfig()
		cfg.EventsJSONLPathOverride = filepath.Join(blocker, "nested", "events.jsonl")
		if err := datacell.WriteAgentChatChannelConfig(root, cfg); err != nil {
			t.Fatalf("write config: %v", err)
		}

		_, err := wakeClaudeAgentFeedForTest(root, WakeRequest{Message: "check"})
		if err == nil || !strings.Contains(err.Error(), "claude_code agent_feed mkdir") {
			t.Fatalf("Wake error = %v, want claude_code agent_feed mkdir error", err)
		}
	})

	t.Run("open append failure when events file path is directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, datacell.DefaultAgentChatChannelConfig())
		if err := fileutil.EnsureDir(eventPath); err != nil {
			t.Fatalf("create directory at event path: %v", err)
		}

		_, err := wakeClaudeAgentFeedForTest(root, WakeRequest{Message: "check"})
		if err == nil || !strings.Contains(err.Error(), "claude_code agent_feed open") {
			t.Fatalf("Wake error = %v, want claude_code agent_feed open error", err)
		}
	})
}

func TestClaudeCodeAdapter_HeadlessContinueAllowedToolsAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("continue mode forwards allowed tools and skips blank tool entries", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		rec, adapter := newRecordingClaudeAdapter("ok")

		res, err := adapter.Wake(
			context.Background(),
			root,
			Binding{
				AgentID:        "claude-headless-1",
				Adapter:        AdapterClaudeCode,
				DispatchMode:   ClaudeDispatchModeHeadless,
				PermissionMode: "acceptEdits",
				AllowedTools:   []string{"Read", "   ", "Edit"},
			},
			WakeRequest{Message: "continue plan"},
		)
		if err != nil {
			t.Fatalf("headless continue wake failed: %v", err)
		}
		if res.DeliveredTo != claudeDeliveredContinueTarget {
			t.Fatalf("DeliveredTo = %q, want %q", res.DeliveredTo, claudeDeliveredContinueTarget)
		}
		joined := strings.Join(rec.args, " ")
		if !strings.Contains(joined, "--continue") || !strings.Contains(joined, "--allowedTools Read,Edit") {
			t.Fatalf("unexpected headless args: %v", rec.args)
		}
	})

	t.Run("runner error with empty output formats concise error", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		adapter := ClaudeCodeAdapter{
			Runner: func(_ context.Context, _, _ string, _ []string) ([]byte, error) {
				return []byte("   \n"), errors.New("exit status 1")
			},
		}

		_, err := adapter.Wake(
			context.Background(),
			root,
			Binding{
				AgentID:      "claude-headless-2",
				DispatchMode: ClaudeDispatchModeHeadless,
				Binary:       "claude-custom",
			},
			WakeRequest{Message: "run check"},
		)
		if err == nil || !strings.Contains(err.Error(), "claude_code headless claude-custom failed") {
			t.Fatalf("Wake error = %v, want headless failure error", err)
		}
	})

	t.Run("direct wakeHeadless rejects forbidden permission mode", func(t *testing.T) {
		t.Parallel()
		_, err := (ClaudeCodeAdapter{}).wakeHeadless(
			context.Background(),
			t.TempDir(),
			Binding{PermissionMode: "bypassPermissions"},
			"msg",
		)
		if err == nil || !strings.Contains(err.Error(), "refusing unsafe permission_mode") {
			t.Fatalf("wakeHeadless error = %v, want unsafe permission_mode error", err)
		}
	})
}

func TestMaybeWakeOnPlanBacklogError_SwallowsWakePrimaryError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := WriteBinding(root, Binding{
		AgentID: "seat-tpm",
		Adapter: "unknown-adapter-for-error-path",
	}); err != nil {
		t.Fatalf("WriteBinding: %v", err)
	}

	// Best-effort: must not panic when WakePrimary returns an error.
	MaybeWakeOnPlanBacklogError(
		context.Background(),
		root,
		objects.KindBacklogItem,
		objects.ObjectStatusInProgress,
		objects.ObjectStatusError,
		map[string]any{
			objects.FieldKeyID:              "BLI-TEST-ERR-1",
			objects.FieldKeyTitle:           "Failing verification item",
			objects.FieldKeyPriorityPlanRef: "PRI-TEST-PLAN-1",
			objects.FieldKeyPriorityTier:    "P0",
		},
	)
}

func TestScriptAndInboxAdapters_FilesystemAndExecutionErrors(t *testing.T) {
	t.Parallel()

	t.Run("script adapter propagates non-zero exit status", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		failScript := filepath.Join(root, "fail-wake.sh")
		if err := fileutil.WriteExecutableFile(failScript, []byte("#!/bin/sh\nexit 7\n")); err != nil {
			t.Fatalf("write failing script: %v", err)
		}

		_, err := (ScriptAdapter{}).Wake(
			context.Background(),
			root,
			Binding{AgentID: "seat-1", Adapter: AdapterScript, Script: "fail-wake.sh"},
			WakeRequest{Message: "wake"},
		)
		if err == nil || !strings.Contains(err.Error(), "primaryorch: script") {
			t.Fatalf("ScriptAdapter.Wake error = %v, want script execution error", err)
		}
	})

	t.Run("inbox adapter fails when inbox parent is a regular file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		inboxRoot := filepath.Join(root, paths.ProjectDataDir, paths.InboxSubdir)
		if err := fileutil.EnsureDir(filepath.Dir(inboxRoot)); err != nil {
			t.Fatalf("ensure .zqk dir: %v", err)
		}
		if err := fileutil.WriteStandardFile(inboxRoot, []byte("blocker")); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		_, err := (InboxAdapter{}).Wake(
			context.Background(),
			root,
			Binding{AgentID: "seat-1", Adapter: AdapterInbox},
			WakeRequest{TaskID: "TASK-1", Message: "hello"},
		)
		if err == nil {
			t.Fatal("expected InboxAdapter.Wake error when inbox parent is a file")
		}
	})

	t.Run("inbox adapter fails when wake file target is a directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		targetDir := filepath.Join(root, paths.ProjectDataDir, paths.InboxSubdir, "seat-1", "wake-TASK-DIR.txt")
		if err := fileutil.EnsureDir(targetDir); err != nil {
			t.Fatalf("create blocking wake target dir: %v", err)
		}

		_, err := (InboxAdapter{}).Wake(
			context.Background(),
			root,
			Binding{AgentID: "seat-1", Adapter: AdapterInbox},
			WakeRequest{TaskID: "TASK-DIR", Message: "hello"},
		)
		if err == nil || !strings.Contains(err.Error(), "primaryorch: inbox write") {
			t.Fatalf("InboxAdapter.Wake error = %v, want inbox write error", err)
		}
	})
}

func TestAntigravityAdapter_PeerSeatSortedFallbackEnvPIDAndErrorPaths(t *testing.T) {
	t.Run("fills ls_address csrf conversation and pid from sorted peer seats and env PID", func(t *testing.T) {
		root := t.TempDir()
		setAntigravityTestEnv(t, "", "", "")
		t.Setenv("ANTIGRAVITY_PID", "54321")

		seatsPath := paths.PeerSeatsPath(root)
		if err := fileutil.EnsureDir(filepath.Dir(seatsPath)); err != nil {
			t.Fatalf("ensure peer seats dir: %v", err)
		}
		seatsPayload := map[string]any{
			"schema_version": "1",
			"seats": map[string]any{
				"seat-alpha": map[string]any{
					"ls_address": "127.0.0.1:61111",
					"csrf_token": "csrf-from-alpha",
				},
				"seat-beta": map[string]any{
					"conversation": "conv-from-beta",
					"pid":          9999,
				},
			},
		}
		raw, err := json.Marshal(seatsPayload)
		if err != nil {
			t.Fatalf("marshal seats: %v", err)
		}
		if err := fileutil.WriteStandardFile(seatsPath, raw); err != nil {
			t.Fatalf("write peer seats: %v", err)
		}

		params, err := resolveAntigravityConnParams(root, Binding{AgentID: "seat-unlisted"})
		if err != nil {
			t.Fatalf("resolveAntigravityConnParams failed: %v", err)
		}
		if params.lsAddr != "127.0.0.1:61111" || params.csrf != "csrf-from-alpha" || params.convID != "conv-from-beta" || params.pid != 54321 {
			t.Fatalf("unexpected resolved params: %+v", params)
		}
	})

	t.Run("missing custom binary returns error", func(t *testing.T) {
		_, err := resolveAntigravityBinary(filepath.Join(t.TempDir(), "does-not-exist-agentapi"))
		if err == nil || !strings.Contains(err.Error(), "agentapi executable not found") {
			t.Fatalf("resolveAntigravityBinary error = %v, want executable not found", err)
		}
	})

	t.Run("nil context blank message and json error payload detection", func(t *testing.T) {
		root := t.TempDir()
		setAntigravityTestEnv(t, "127.0.0.1:51753", "csrf-xyz", "conv-err-1")

		errScript := filepath.Join(root, "mock_agentapi_err.sh")
		if err := fileutil.WriteExecutableFile(errScript, []byte("#!/bin/sh\necho '{\"error\":\"unauthorized\"}'\n")); err != nil {
			t.Fatalf("write error payload script: %v", err)
		}

		var nilCtx context.Context
		_, err := (AntigravityAdapter{AgentAPIBin: errScript}).Wake(
			nilCtx,
			root,
			Binding{AgentID: "peer-1", Adapter: AdapterAntigravity},
			WakeRequest{TaskID: "TASK-77", Persona: PersonaTPM, Message: "   "},
		)
		if err == nil || !strings.Contains(err.Error(), "agentapi response error") {
			t.Fatalf("Wake error = %v, want agentapi response error", err)
		}
	})

	t.Run("resolveAgentAPIBin discovers agentapi and agy from PATH", func(t *testing.T) {
		t.Setenv("AGENTAPI", "")
		t.Setenv("ANTIGRAVITY_AGENTAPI_EXE", "")
		t.Setenv("HOME", t.TempDir())

		agentapiDir := t.TempDir()
		agentapiPath := filepath.Join(agentapiDir, "agentapi")
		if err := fileutil.WriteExecutableFile(agentapiPath, []byte("#!/bin/sh\nexit 0\n")); err != nil {
			t.Fatalf("write mock agentapi: %v", err)
		}
		t.Setenv("PATH", agentapiDir)

		got, err := resolveAgentAPIBin()
		if err != nil || got != agentapiPath {
			t.Fatalf("resolveAgentAPIBin (agentapi) = (%q, %v), want (%q, nil)", got, err, agentapiPath)
		}

		agyDir := t.TempDir()
		agyPath := filepath.Join(agyDir, "agy")
		if err := fileutil.WriteExecutableFile(agyPath, []byte("#!/bin/sh\nexit 0\n")); err != nil {
			t.Fatalf("write mock agy: %v", err)
		}
		t.Setenv("PATH", agyDir)

		got, err = resolveAgentAPIBin()
		if err != nil || got != agyPath {
			t.Fatalf("resolveAgentAPIBin (agy) = (%q, %v), want (%q, nil)", got, err, agyPath)
		}
	})
}

func TestWakeLeaseAndMessage_StartErrorAndEmptyAttentivenessFallback(t *testing.T) {
	t.Parallel()

	t.Run("runLeasedWakeCommand returns start error for missing executable", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		missingBin := filepath.Join(root, "nonexistent-wake-binary")
		cmd := buildAntigravityWakeCmd(context.Background(), root, missingBin, antigravityConnParams{
			lsAddr: "127.0.0.1:51753",
			csrf:   "csrf-missing",
			convID: "conv-missing",
		}, "wake")

		out, skipped, pid, err := runLeasedWakeCommand(context.Background(), root, "conv-missing", "seat-1", AdapterAntigravity, cmd)
		if err == nil {
			t.Fatal("expected cmd.Start error for missing binary")
		}
		if skipped || pid != 0 || len(out) != 0 {
			t.Fatalf("unexpected return values on start error: out=%q skipped=%v pid=%d", string(out), skipped, pid)
		}
	})

	t.Run("AppendAttentivenessContext falls back to default wake message when all inputs empty", func(t *testing.T) {
		t.Parallel()
		got := AppendAttentivenessContext("   ", "   ", []BacklogBrief{{ID: "   ", Title: "ignored"}})
		want := defaultWakeMessage(WakeRequest{})
		if got != want {
			t.Fatalf("AppendAttentivenessContext empty = %q, want %q", got, want)
		}
	})
}
