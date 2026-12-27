package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/ossharness/ossharnesstest"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const launchTestModel = "qwen-coder:7b"

var launchTestModels = []ossharnesstest.Model{
	{Name: "nomic-embed-text:latest", Capabilities: []string{"embedding"}},
	{Name: launchTestModel, Capabilities: []string{"completion", "tools"}},
}

type launchFixture struct {
	root     string
	provider storage.ObjectStorageProvider
	exec     *launchFakeExecutor
}

// newLaunchFixture is an in-process project with the default agent persona seated
// and the seating pack and MCP tool server replaced by hermetic fakes.
func newLaunchFixture(t *testing.T) *launchFixture {
	t.Helper()
	root, provider, cleanup := setupAgentInProcessProject(t)
	t.Cleanup(cleanup)
	if err := provider.Create(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:          objects.ConstPersonaDefaultAgent,
		objects.FieldKeyKind:        objects.KindPersona,
		objects.FieldKeyTitle:       "Default Agent",
		objects.FieldKeyName:        "Default Agent",
		objects.FieldKeyRole:        "agent",
		objects.FieldKeyStatus:      objects.ObjectStatusApproved,
		objects.FieldKeyDescription: "Default agent persona for launch tests",
	}); err != nil {
		t.Fatalf("seed default agent persona: %v", err)
	}
	fx := &launchFixture{root: root, provider: provider, exec: &launchFakeExecutor{}}
	prevPack, prevExec, prevStart := launchSeatingPack, newLaunchMCPExecutor, launchStartOllamaServer
	launchSeatingPack = func(string, logging.Logger) (int, error) { return 0, nil }
	newLaunchMCPExecutor = func(context.Context, string, string) (swarm.Executor, error) { return fx.exec, nil }
	launchStartOllamaServer = func(string, string) error {
		t.Fatal("launch must not start a server unless --start-server is set")
		return nil
	}
	t.Cleanup(func() {
		launchSeatingPack, newLaunchMCPExecutor, launchStartOllamaServer = prevPack, prevExec, prevStart
	})
	return fx
}

// newOllamaLaunchFixture adds a fake local Ollama endpoint serving launchTestModels.
func newOllamaLaunchFixture(t *testing.T) (*launchFixture, *ossharnesstest.Endpoint) {
	t.Helper()
	fx := newLaunchFixture(t)
	ep := ossharnesstest.New(ossharnesstest.Options{Ollama: true, Models: launchTestModels})
	t.Cleanup(ep.Close)
	return fx, ep
}

func (fx *launchFixture) launch(t *testing.T, args ...string) (launchResult, string, error) {
	t.Helper()
	out, err := executeAgentCommand(t, fx.root, fx.provider, append([]string{"launch", "--format", "json"}, args...)...)
	var res launchResult
	if start := strings.Index(out, "{"); err == nil && start >= 0 {
		if jsonErr := json.Unmarshal([]byte(out[start:]), &res); jsonErr != nil {
			t.Fatalf("decode launch JSON: %v\n%s", jsonErr, out)
		}
	}
	return res, out, err
}

func (fx *launchFixture) profileExists(seat string) bool {
	path, err := ossharness.ProfilePath(fx.root, seat)
	if err != nil {
		return false
	}
	_, statErr := fileutil.Stat(path)
	return statErr == nil
}

func TestAgentLaunch_DryRunSelectsToolsModelWithoutSeating(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)

	res, out, err := fx.launch(t, "--endpoint", ep.URL, "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if res.Status != launchStatusHealthy || res.Health.Model != launchTestModel || !res.Health.Warmed {
		t.Fatalf("health = %+v (status %q), want warmed %s", res.Health, res.Status, launchTestModel)
	}
	if res.Seat != nil || fx.profileExists("oss-ollama") {
		t.Fatal("--dry-run must not seat the model")
	}
	if ep.Warmups() != 1 {
		t.Fatalf("warm-ups = %d, want 1", ep.Warmups())
	}
}

func TestAgentLaunch_FailsClosed(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	t.Setenv("LAUNCH_TEST_EMPTY_KEY", "")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"endpoint down", []string{"--endpoint", dead.URL}, "ollama serve"},
		{"model not installed", []string{"--endpoint", ep.URL, "--model", "llama9:400b"}, "never downloads"},
		{"embedding-only model", []string{"--endpoint", ep.URL, "--model", "nomic-embed-text:latest"}, "embedding"},
		{"network endpoint required", []string{"--provider", "vllm"}, "--endpoint"},
		{"empty api key env", []string{"--endpoint", ep.URL, "--api-key-env", "LAUNCH_TEST_EMPTY_KEY"}, "LAUNCH_TEST_EMPTY_KEY"},
		{"unknown persona", []string{"--endpoint", ep.URL, "--persona-ref", "PER-NOPE-404"}, "PER-NOPE-404"},
		{"start-server needs local ollama", []string{"--provider", "openai-compatible", "--endpoint", dead.URL, "--start-server"}, "local Ollama"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, out, err := fx.launch(t, append(tc.args, "--no-run")...)
			if err == nil || !strings.Contains(err.Error()+out, tc.want) {
				t.Fatalf("err = %v, want fail-closed error mentioning %q\n%s", err, tc.want, out)
			}
		})
	}
	if fx.profileExists("oss-ollama") || fx.profileExists("oss-openai-compatible") {
		t.Fatal("a failed launch must not leave a seat profile")
	}
}

func TestAgentLaunch_StartServerWaitsForLocalOllama(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	var started atomic.Bool
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !started.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		ep.Config.Handler.ServeHTTP(w, r)
	}))
	defer gate.Close()
	launchStartOllamaServer = func(_, endpoint string) error {
		if endpoint != gate.URL {
			t.Errorf("started server for %s, want %s", endpoint, gate.URL)
		}
		started.Store(true)
		return nil
	}

	res, out, err := fx.launch(t, "--endpoint", gate.URL, "--start-server", "--dry-run", "--probe-timeout", "20s")
	if err != nil || !res.ServerStarted || res.Health.Model != launchTestModel {
		t.Fatalf("start-server launch = (%+v, %v)\n%s", res, err, out)
	}
}

func TestAgentLaunch_NoRunSeatsAndBuildsKernelHandoff(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)
	planID, bliID := seedLaunchResumeState(t, fx)

	res, out, err := fx.launch(t, "--endpoint", ep.URL, "--resume-from", "claude-code", "--prompt", "finish the docs", "--no-run")
	if err != nil {
		t.Fatalf("no-run launch: %v\n%s", err, out)
	}
	if res.Status != launchStatusSeated || res.Seat == nil {
		t.Fatalf("status = %q seat = %+v, want seated", res.Status, res.Seat)
	}
	if res.Seat.AccountID != "ACC-AGENT-OSS-OLLAMA" || res.Seat.PersonaRef != objects.ConstPersonaDefaultAgent || res.Seat.Vendor != "ollama" {
		t.Fatalf("seat = %+v", res.Seat)
	}
	if _, err := fx.provider.Read(context.Background(), pkgctx.NewSystemSecurityContext(), res.Seat.AccountID); err != nil {
		t.Fatalf("seat account not provisioned: %v", err)
	}
	profile, err := ossharness.ReadProfile(fx.root, "oss-ollama")
	if err != nil || profile.Model != launchTestModel || profile.APIBaseURL != ep.APIBaseURL() {
		t.Fatalf("profile = (%+v, %v)", profile, err)
	}

	h := res.Handoff
	if h == nil || h.LeadPlanID != planID || h.TaskID != bliID {
		t.Fatalf("handoff = %+v, want plan %s task %s", h, planID, bliID)
	}
	if len(h.Steers) != 1 || !strings.Contains(h.Steers[0].Summary, "rerun the parity test") {
		t.Fatalf("steers = %+v, want the unacked steer to the seat", h.Steers)
	}
	if h.LastStatus == nil || h.LastStatus.AgentID != "claude-code" || !strings.Contains(h.LastStatus.Message, "quota exhausted") {
		t.Fatalf("last status = %+v, want claude-code's last mesh_status", h.LastStatus)
	}
	for _, want := range []string{planID, bliID, "rerun the parity test", "quota exhausted", "finish the docs"} {
		if !strings.Contains(res.HandoffText, want) {
			t.Fatalf("handoff text missing %q:\n%s", want, res.HandoffText)
		}
	}
	if len(ep.Requests()) != 0 || len(fx.exec.callNames()) != 0 {
		t.Fatal("--no-run must not start the agent loop")
	}
}

func TestAgentLaunch_NoRunIdleKernelUsesStandingContext(t *testing.T) {
	fx, ep := newOllamaLaunchFixture(t)

	res, out, err := fx.launch(t, "--endpoint", ep.URL, "--seat", "Local Qwen", "--no-run")
	if err != nil || res.Seat == nil || res.Seat.SeatID != "local-qwen" {
		t.Fatalf("idle no-run = (%+v, %v)\n%s", res.Seat, err, out)
	}
	if res.Handoff == nil || res.Handoff.TaskID != "" || res.Handoff.LeadPlanID != "" {
		t.Fatalf("idle handoff = %+v, want no plan or task", res.Handoff)
	}
	if !strings.Contains(res.HandoffText, "Kernel handoff for seat local-qwen") || !strings.Contains(res.HandoffText, "Standing mandates") {
		t.Fatalf("handoff text lacks the standing kernel context:\n%s", res.HandoffText)
	}
	if strings.Contains(res.HandoffText, "host: "+agentprompt.HostClaudeCode) {
		t.Fatalf("standing context is composed for the claude_code host, not the launched model:\n%s", res.HandoffText)
	}
	if _, err := fileutil.Stat(filepath.Join(fx.root, "OLLAMA.md")); err != nil {
		t.Fatalf("agent-onboard did not prime the Ollama boot directive: %v", err)
	}
}

func seedLaunchResumeState(t *testing.T, fx *launchFixture) (string, string) {
	t.Helper()
	ctx, sec := pkgctx.WithPromoteOnCreate(context.Background()), pkgctx.NewSystemSecurityContext()
	planID, bliID := "PRI-LAUNCH-RESUME-001", "BLI-LAUNCH-RESUME-001"
	objs := []map[string]any{
		{
			objects.FieldKeyID: planID, objects.FieldKeyKind: objects.KindPriorityPlan,
			objects.FieldKeyTitle: "Resume after quota", objects.FieldKeyDescription: "Lead plan the launched seat resumes",
			objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyActiveOrder: 1,
		},
		{
			objects.FieldKeyID: bliID, objects.FieldKeyKind: objects.KindBacklogItem,
			objects.FieldKeyTitle: "Half-finished harness docs", objects.FieldKeyDescription: "In-progress item left by the previous seat",
			objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyPriorityPlanRef: planID,
		},
	}
	for _, obj := range objs {
		if err := fx.provider.Create(ctx, sec, obj); err != nil {
			t.Fatalf("seed %s: %v", obj[objects.FieldKeyID], err)
		}
	}
	events := []agentfeed.AppendEventInput{
		{Message: "claude-code: quota exhausted mid-way through " + bliID, AgentID: "claude-code",
			Sender: agentfeed.FeedSenderMeshStatus, EventType: agentfeed.FeedEventTypeMeshStatus},
		{Message: "please rerun the parity test before pushing", AgentID: "cursor-tpm", ToAgentID: "oss-ollama",
			Sender: agentfeed.FeedSenderHumanSteer, EventType: agentfeed.FeedEventTypeSteering},
	}
	for _, ev := range events {
		ev.ProjectRoot = fx.root
		if _, err := agentfeed.AppendEvent(ev); err != nil {
			t.Fatalf("seed feed event: %v", err)
		}
	}
	return planID, bliID
}

func TestAgentLaunch_RunsModelBehindKernelHooks(t *testing.T) {
	fx := newLaunchFixture(t)
	write := swarm.DefaultToolPrefix() + "write_file"
	whatsNext := swarm.DefaultToolPrefix() + "whats_next"
	ep := ossharnesstest.New(ossharnesstest.Options{
		Models:      launchTestModels,
		BearerToken: "test-only-token",
		Replies: []ossharnesstest.Reply{
			{ToolCalls: []ossharnesstest.ToolCall{{Name: write, Arguments: `{"path":".zqk/process/backlog/x.yaml","content":"x"}`}}},
			{ToolCalls: []ossharnesstest.ToolCall{{Name: whatsNext, Arguments: `{}`}}},
			{Content: "Status: picked up the lead plan; next is the docs pass."},
		},
	})
	defer ep.Close()
	t.Setenv("LAUNCH_TEST_KEY", "test-only-token")
	t.Setenv(zqkenv.AgentID().Name(), "operator-seat")

	res, out, err := fx.launch(t, "--provider", "openai-compatible", "--endpoint", ep.APIBaseURL(),
		"--api-key-env", "LAUNCH_TEST_KEY", "--max-continuations", "0")
	if err != nil {
		t.Fatalf("launch run: %v\n%s", err, out)
	}
	if strings.Contains(out, "test-only-token") {
		t.Fatal("launch output leaked the API key")
	}
	if res.Status != launchStatusFinished || res.Run == nil || res.Run.HookDenials != 1 {
		t.Fatalf("run = %+v (status %q), want finished with one hook denial", res.Run, res.Status)
	}
	if !strings.Contains(res.Run.Result, "docs pass") {
		t.Fatalf("result = %q", res.Run.Result)
	}
	if got := fx.exec.callNames(); len(got) != 1 || got[0] != whatsNext {
		t.Fatalf("tool server saw %v; the denied protected write must never reach it", got)
	}
	if !fx.exec.closed {
		t.Fatal("tool server must be closed after the run")
	}
	if zqkenv.AgentID().Get() != "operator-seat" {
		t.Fatalf("%s not restored: %q", zqkenv.AgentID().Name(), zqkenv.AgentID().Get())
	}
	assertLaunchRunRequests(t, ep)
	assertLaunchFeedStatuses(t, fx.root, "oss-openai-compatible")
}

func assertLaunchRunRequests(t *testing.T, ep *ossharnesstest.Endpoint) {
	t.Helper()
	reqs := ep.Requests()
	if len(reqs) != 3 {
		t.Fatalf("chat requests = %d, want 3", len(reqs))
	}
	first := reqs[0]
	if first.Model != launchTestModel || len(first.ToolNames) != 3 {
		t.Fatalf("first request = model %q tools %v", first.Model, first.ToolNames)
	}
	transcript, err := json.Marshal(reqs[1].Messages)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	for _, want := range []string{"Kernel handoff for seat oss-openai-compatible", "ALLOWLIST DENY", "pre-edit"} {
		if !strings.Contains(string(transcript), want) {
			t.Fatalf("model transcript missing %q:\n%s", want, transcript)
		}
	}
}

func assertLaunchFeedStatuses(t *testing.T, root, seat string) {
	t.Helper()
	tail, err := agentfeed.TailEvents(root, agentfeed.TailFilter{
		Limit: 10, EventTypes: []string{agentfeed.FeedEventTypeMeshStatus}, AgentID: seat,
	})
	if err != nil || len(tail.Events) != 2 {
		t.Fatalf("seat mesh_status events = %d (err %v), want start and end", len(tail.Events), err)
	}
	if !strings.Contains(tail.Events[0].Message, "started") || !strings.Contains(tail.Events[1].Message, "finished") {
		t.Fatalf("feed statuses = %q / %q", tail.Events[0].Message, tail.Events[1].Message)
	}
}
