package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/swarm"
)

func TestInvokeLaunchHook_PropagatesPayloadAndRunErrors(t *testing.T) {
	var target map[string]any
	ran := false
	run := func(io.Reader, io.Writer) error { ran = true; return nil }
	if err := invokeLaunchHook(run, map[string]any{"bad": make(chan int)}, &target); err == nil || ran {
		t.Fatalf("unmarshalable payload: err=%v ran=%t, want a marshal error before the hook runs", err, ran)
	}
	hookErr := errors.New("hook binary crashed")
	failing := func(io.Reader, io.Writer) error { return hookErr }
	if err := invokeLaunchHook(failing, map[string]any{}, &target); !errors.Is(err, hookErr) {
		t.Fatalf("hook run err = %v, want %v", err, hookErr)
	}
	decision := func(in io.Reader, out io.Writer) error {
		raw, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, `{"echo":`+string(raw)+`}`)
		return err
	}
	if err := invokeLaunchHook(decision, map[string]any{"k": "v"}, &target); err != nil {
		t.Fatalf("decision hook: %v", err)
	}
	if echo, ok := target["echo"].(map[string]any); !ok || echo["k"] != "v" {
		t.Fatalf("decoded decision = %v, want the payload echoed back", target)
	}
}

func TestLaunchGuardedExecutor_AppliesSearchRewriteAndNote(t *testing.T) {
	hooks := newLaunchHooksFixture(t)
	inner := &launchFakeExecutor{}
	guarded := &launchGuardedExecutor{inner: inner, hooks: hooks}

	out, err := guarded.ExecuteToolCall(context.Background(), launchToolCall(swarm.ExecuteBashToolName(), map[string]any{"command": "grep -rn 'launchHooks' ."}))
	if err != nil {
		t.Fatalf("rewritten search call: %v", err)
	}
	inner.mu.Lock()
	calls := append([]llm.ToolCall(nil), inner.calls...)
	inner.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("inner executor saw %d calls, want 1", len(calls))
	}
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(calls[0].Arguments), &args); err != nil {
		t.Fatalf("decode forwarded arguments: %v", err)
	}
	if cmd := args.Command; strings.Contains(cmd, "-rn") || !strings.Contains(cmd, "grep") || !strings.Contains(cmd, "launchHooks") {
		t.Fatalf("command reaching the tool server = %q, want the pre-command search rewrite", cmd)
	}
	if !strings.Contains(out, "pre-command hook: ") {
		t.Fatalf("tool output = %q, want the pre-command note appended", out)
	}
	if guarded.denials.Load() != 0 {
		t.Fatalf("denials = %d, a rewrite is not a denial", guarded.denials.Load())
	}
}
