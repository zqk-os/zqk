package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/ossharness/ossharnesstest"
	"github.com/zqk-os/zqk/pkg/swarm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// launchCloseErrExecutor is a tool server whose shutdown fails.
type launchCloseErrExecutor struct{ *launchFakeExecutor }

func (e launchCloseErrExecutor) Close() error {
	if err := e.launchFakeExecutor.Close(); err != nil {
		return err
	}
	return errors.New("tool server did not exit cleanly")
}

// newScriptlessLaunchFixture serves launchTestModels on an OpenAI-compatible endpoint
// that never calls a tool, with the seat tool server built by newExec.
func newScriptlessLaunchFixture(t *testing.T, newExec func(*launchFixture) (swarm.Executor, error)) (*launchFixture, *ossharnesstest.Endpoint) {
	t.Helper()
	fx := newLaunchFixture(t)
	ep := ossharnesstest.New(ossharnesstest.Options{Models: launchTestModels})
	t.Cleanup(ep.Close)
	newLaunchMCPExecutor = func(context.Context, string, string) (swarm.Executor, error) { return newExec(fx) }
	return fx, ep
}

func TestAgentLaunch_RunWithoutToolCallsReportsFailure(t *testing.T) {
	fx, ep := newScriptlessLaunchFixture(t, func(fx *launchFixture) (swarm.Executor, error) {
		return launchCloseErrExecutor{fx.exec}, nil
	})

	_, out, err := fx.launch(t, "--provider", "openai-compatible", "--endpoint", ep.APIBaseURL(), "--max-continuations", "1")
	if err == nil || !strings.Contains(err.Error(), "run launch-oss-openai-compatible-") {
		t.Fatalf("err = %v, want the seat run failure\n%s", err, out)
	}
	var res launchResult
	if start := strings.Index(out, "{"); start < 0 || json.NewDecoder(strings.NewReader(out[start:])).Decode(&res) != nil {
		t.Fatalf("failed run did not write a launch result:\n%s", out)
	}
	if res.Status != launchStatusFailed || res.Run == nil || res.Run.Error == "" {
		t.Fatalf("result = status %q run %+v, want failed with the run error", res.Status, res.Run)
	}
	if !fx.exec.closed {
		t.Fatal("tool server must be closed even when its shutdown errors")
	}
	tail, err := agentfeed.TailEvents(fx.root, agentfeed.TailFilter{
		Limit: 10, EventTypes: []string{agentfeed.FeedEventTypeMeshStatus}, AgentID: "oss-openai-compatible",
	})
	if err != nil || len(tail.Events) != 2 || !strings.Contains(tail.Events[1].Message, "failed: ") {
		t.Fatalf("seat feed statuses = %+v (err %v), want a failed end status", tail.Events, err)
	}
}

func TestAgentLaunch_ToolServerStartFailureFailsClosed(t *testing.T) {
	fx, ep := newScriptlessLaunchFixture(t, func(*launchFixture) (swarm.Executor, error) {
		return nil, errors.New("mcp serve exited")
	})
	_, out, err := fx.launch(t, "--provider", "openai-compatible", "--endpoint", ep.APIBaseURL())
	if err == nil || !strings.Contains(err.Error(), "start the seat tool server") {
		t.Fatalf("err = %v, want a tool-server start failure\n%s", err, out)
	}
	if len(ep.Requests()) != 0 {
		t.Fatal("the model must not run without the guarded tool server")
	}
}

func TestLaunchLLMConfig_TimeoutFlagOverridesDefault(t *testing.T) {
	target := ossharness.Target{Provider: ossharness.ProviderOllama, APIBaseURL: "http://127.0.0.1:11434/v1", Model: launchTestModel}
	cmd := NewLaunchCmd()
	if cfg := launchLLMConfig(cmd, target); cfg.Timeout != launchLLMTimeout || cfg.TimeoutSource != "agent launch" {
		t.Fatalf("default config timeout = %s (%s)", cfg.Timeout, cfg.TimeoutSource)
	}
	if err := cmd.Flags().Set(cli.FlagTimeout, "90s"); err != nil {
		t.Fatalf("set --%s: %v", cli.FlagTimeout, err)
	}
	cfg := launchLLMConfig(cmd, target)
	if cfg.Timeout != 90*time.Second || cfg.TimeoutSource != llm.TimeoutSourceFlag || cfg.ChatModel != launchTestModel {
		t.Fatalf("--timeout config = %+v", cfg)
	}
}

func TestSetLaunchAgentIdentity_RestoresPreviousValue(t *testing.T) {
	env := zqkenv.AgentID()
	t.Setenv(env.Name(), "operator-seat")
	restore, err := setLaunchAgentIdentity("oss-ollama")
	if err != nil || env.Get() != "oss-ollama" {
		t.Fatalf("set identity = %q, %v", env.Get(), err)
	}
	restore()
	if env.Get() != "operator-seat" {
		t.Fatalf("identity restored to %q, want operator-seat", env.Get())
	}

	t.Setenv(env.Name(), "")
	restore, err = setLaunchAgentIdentity("oss-ollama")
	if err != nil {
		t.Fatalf("set identity: %v", err)
	}
	restore()
	if got := env.Get(); got != "" {
		t.Fatalf("identity left as %q, want unset", got)
	}
}

func TestResolveLaunchWorkDir_StaysInsideProject(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "worktrees", "seat")
	if err := fileutil.EnsureDir(inside); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	env := zqkenv.AgentWorktreeRoot()
	t.Setenv(env.Name(), inside)
	if got := resolveLaunchWorkDir(root); got != inside {
		t.Fatalf("work dir = %q, want the in-project worktree %q", got, inside)
	}
	t.Setenv(env.Name(), t.TempDir())
	if got := resolveLaunchWorkDir(root); got != root {
		t.Fatalf("work dir = %q, want the project root for an outside worktree", got)
	}
}

func TestLaunchStatusMessages(t *testing.T) {
	seat := launchSeat{SeatID: "oss-ollama"}
	target := ossharness.Target{Provider: ossharness.ProviderOllama, Model: launchTestModel, Endpoint: "http://127.0.0.1:11434"}
	starts := map[string]ossharness.ResumeBrief{
		"; resuming BLI-1 from claude-code": {TaskID: "BLI-1", LeadPlanID: "PRI-1", ResumeFrom: "claude-code"},
		"; resuming plan PRI-1":             {LeadPlanID: "PRI-1"},
		"(http://127.0.0.1:11434)":          {},
	}
	for suffix, brief := range starts {
		if msg := launchStartMessage(seat, target, brief); !strings.HasSuffix(msg, suffix) {
			t.Errorf("start message %q, want suffix %q", msg, suffix)
		}
	}
	failed := launchEndMessage(seat, launchRunReport{ExecutionID: "launch-1", Error: "model gave up", PromptTokens: 3, CompletionTokens: 4})
	if !strings.Contains(failed, "run launch-1 failed: model gave up (7 tokens") {
		t.Fatalf("failed end message = %q", failed)
	}
	finished := launchEndMessage(seat, launchRunReport{ExecutionID: "launch-2", Result: "docs pass next"})
	if !strings.Contains(finished, "run launch-2 finished") || !strings.HasSuffix(finished, "\ndocs pass next") {
		t.Fatalf("finished end message = %q", finished)
	}
}
