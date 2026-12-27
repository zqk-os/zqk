package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// launchFakeExecutor stands in for the seat's `zqk mcp serve` tool server.
type launchFakeExecutor struct {
	mu     sync.Mutex
	calls  []llm.ToolCall
	closed bool
}

func (f *launchFakeExecutor) GetTools(context.Context) ([]llm.ToolDefinition, error) {
	names := []string{swarm.ExecuteBashToolName(), swarm.DefaultToolPrefix() + "write_file", swarm.DefaultToolPrefix() + "whats_next"}
	tools := make([]llm.ToolDefinition, 0, len(names))
	for _, name := range names {
		tools = append(tools, llm.ToolDefinition{
			Name:       name,
			Parameters: map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	return tools, nil
}

func (f *launchFakeExecutor) ExecuteToolCall(_ context.Context, call llm.ToolCall) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return `{"ok":true}`, nil
}

func (f *launchFakeExecutor) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *launchFakeExecutor) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		names = append(names, c.Name)
	}
	return names
}

func newLaunchHooksFixture(t *testing.T) *launchHooks {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.agent.launch_hooks",
		SeedSchemaPlane: true,
	})
	return &launchHooks{
		sec:              pkgctx.NewSystemSecurityContext(),
		sp:               proj.FileStorage,
		projectRoot:      proj.Root,
		workDir:          proj.Root,
		sessionID:        "launch-test-session",
		seatID:           "oss-ollama",
		personaRef:       objects.ConstPersonaDefaultAgent,
		maxContinuations: 2,
	}
}

func launchToolCall(name string, args map[string]any) llm.ToolCall {
	raw, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return llm.ToolCall{ID: "call-1", Name: name, Arguments: string(raw)}
}

func TestLaunchHooks_ScreenRoutesToolCallsThroughSharedHooks(t *testing.T) {
	hooks := newLaunchHooksFixture(t)
	ctx := context.Background()
	bash := swarm.ExecuteBashToolName()
	write := swarm.DefaultToolPrefix() + "write_file"

	cases := []struct {
		name     string
		call     llm.ToolCall
		wantHook string
	}{
		{"read-only tool passes untouched", launchToolCall(swarm.DefaultToolPrefix()+"whats_next", map[string]any{}), ""},
		{"ordinary write is allowed", launchToolCall(write, map[string]any{"path": "src/main.go", "content": "package main"}), ""},
		{"go test command is allowed", launchToolCall(bash, map[string]any{"command": "go test ./..."}), ""},
		{"write into .zqk/process is denied by pre-edit", launchToolCall(write, map[string]any{"path": ".zqk/process/backlog/x.yaml", "content": "x"}), "pre-edit"},
		{"shell redirect into .zqk/process is denied by pre-command", launchToolCall(bash, map[string]any{"command": "echo x > .zqk/process/backlog/x.yaml"}), "pre-command"},
		{"malformed arguments fail closed", llm.ToolCall{Name: write, Arguments: "{not json"}, "pre-tool"},
		{"write without a path fails closed", launchToolCall(write, map[string]any{"content": "x"}), "pre-edit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hooks.screen(ctx, tc.call)
			if got.hook != tc.wantHook {
				t.Fatalf("hook = %q (denied=%q), want %q", got.hook, got.denied, tc.wantHook)
			}
			if (tc.wantHook == "") != (got.denied == "") {
				t.Fatalf("denied = %q for hook %q", got.denied, got.hook)
			}
			if tc.wantHook == "" && got.call.Arguments != tc.call.Arguments {
				t.Fatalf("allowed call arguments changed: %s -> %s", tc.call.Arguments, got.call.Arguments)
			}
		})
	}
}

func TestLaunchGuardedExecutor_DeniesWithToolErrorAndCounts(t *testing.T) {
	hooks := newLaunchHooksFixture(t)
	inner := &launchFakeExecutor{}
	guarded := &launchGuardedExecutor{inner: inner, hooks: hooks}
	ctx := context.Background()

	_, err := guarded.ExecuteToolCall(ctx, launchToolCall(swarm.DefaultToolPrefix()+"write_file", map[string]any{"path": ".zqk/process/a.yaml", "content": "x"}))
	if err == nil || !strings.HasPrefix(err.Error(), "ALLOWLIST DENY") {
		t.Fatalf("protected write error = %v, want an ALLOWLIST DENY tool error", err)
	}
	if out, err := guarded.ExecuteToolCall(ctx, launchToolCall(swarm.DefaultToolPrefix()+"whats_next", map[string]any{})); err != nil || out == "" {
		t.Fatalf("allowed call = (%q, %v)", out, err)
	}
	if got := inner.callNames(); len(got) != 1 || got[0] != swarm.DefaultToolPrefix()+"whats_next" {
		t.Fatalf("inner executor saw %v; denied calls must never reach it", got)
	}
	if guarded.denials.Load() != 1 {
		t.Fatalf("denials = %d, want 1", guarded.denials.Load())
	}
	tools, err := guarded.GetTools(ctx)
	if err != nil || len(tools) != 3 {
		t.Fatalf("GetTools = (%d, %v), want the inner tool list", len(tools), err)
	}
	if err := guarded.Close(); err != nil || !inner.closed {
		t.Fatalf("Close = %v closed=%t", err, inner.closed)
	}
}

func TestLaunchHooks_ContinuationVerifierFollowsStopHook(t *testing.T) {
	hooks := newLaunchHooksFixture(t)
	ctx := context.Background()
	verify := hooks.continuationVerifier()

	if feedback, err := verify(ctx, nil); err != nil || feedback != "" {
		t.Fatalf("idle kernel: feedback=%q err=%v, want the run allowed to stop", feedback, err)
	}

	if err := hooks.sp.Create(ctx, hooks.sec, map[string]any{
		objects.FieldKeyID:            "PRI-LAUNCH-HOOK-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Launch hook continuation",
		objects.FieldKeyDescription:   "Keep the launched seat moving",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	stateDir := filepath.Join(hooks.projectRoot, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(stateDir, defaultMarkerFilename), []byte("active")); err != nil {
		t.Fatalf("write CAP marker: %v", err)
	}
	feedback, err := verify(ctx, nil)
	if err != nil || !strings.Contains(feedback, "PRI-LAUNCH-HOOK-001") {
		t.Fatalf("active CAP plan: feedback=%q err=%v, want a continuation naming the plan", feedback, err)
	}
}

func TestLaunchHooks_SessionStartBriefNamesActivePlan(t *testing.T) {
	hooks := newLaunchHooksFixture(t)
	ctx := context.Background()
	if err := hooks.sp.Create(ctx, hooks.sec, map[string]any{
		objects.FieldKeyID:            "PRI-LAUNCH-BRIEF-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Launch brief plan",
		objects.FieldKeyDescription:   "Session brief",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
	}); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	if brief := hooks.sessionStartContext(ctx); !strings.Contains(brief, "PRI-LAUNCH-BRIEF-001") {
		t.Fatalf("session-start brief missing the active plan:\n%s", brief)
	}
}

func TestLaunchHostTool_MapsMCPToolsToHostTools(t *testing.T) {
	cases := map[string]string{
		swarm.ExecuteBashToolName():               launchHostToolShell,
		"execute_bash":                            launchHostToolShell,
		swarm.DefaultToolPrefix() + "write_file":  launchHostToolWrite,
		swarm.DefaultToolPrefix() + "write_code":  launchHostToolWrite,
		swarm.DefaultToolPrefix() + "object_list": "",
	}
	for name, want := range cases {
		if got := launchHostToolName(name); got != want {
			t.Errorf("launchHostTool(%q) = %q, want %q", name, got, want)
		}
	}
}

func launchHostToolName(name string) string {
	hostTool, argKey, inputKey := launchHostTool(name)
	if (hostTool == "") != (argKey == "" && inputKey == "") {
		panic("launchHostTool returned a partial mapping for " + name)
	}
	return hostTool
}
