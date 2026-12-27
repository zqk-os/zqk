package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestAddRetryStage_GuardsAndContextCanceledDuringBackoff(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("transient")
	otherErr := errors.New("fatal")

	// Empty name and nil fn are ignored cleanly.
	b := NewBuilder("retry-guards", nil)
	b.AddRetryStage("", 2, time.Millisecond, sentinel, func(_ *Context, p any) (any, error) { return p, nil })
	b.AddRetryStage("nil-fn", 2, time.Millisecond, sentinel, nil)
	if len(b.stages) != 0 {
		t.Fatalf("expected 0 stages, got %d", len(b.stages))
	}

	// Non-sentinel error does not retry.
	attempts := 0
	b2 := NewBuilder("retry-non-sentinel", nil)
	b2.AddRetryStage("non-sentinel", 3, time.Second, sentinel, func(_ *Context, _ any) (any, error) {
		attempts++
		return nil, otherErr
	})
	_, err := b2.Build().Run(&Context{Ctx: context.Background(), Outcome: map[string]any{}}, "in")
	if !errors.Is(err, otherErr) || attempts != 1 {
		t.Fatalf("expected single attempt with otherErr, got attempts=%d err=%v", attempts, err)
	}

	// Context cancellation during retry backoff exits immediately and stops timer.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelAttempts := 0
	b3 := NewBuilder("retry-cancel", nil)
	b3.AddRetryStage("cancel-backoff", 3, 5*time.Second, sentinel, func(_ *Context, _ any) (any, error) {
		cancelAttempts++
		cancel()
		return nil, sentinel
	})
	start := time.Now()
	_, err = b3.Build().Run(&Context{Ctx: ctx, Outcome: map[string]any{}}, "in")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if cancelAttempts != 1 || time.Since(start) >= time.Second {
		t.Fatalf("expected fast cancellation after 1 attempt, got attempts=%d elapsed=%v", cancelAttempts, time.Since(start))
	}
}

func TestPlanRouter_EdgeBranchesAndTagResolution(t *testing.T) {
	t.Parallel()

	r := NewPipelineRouter()
	if _, err := r.Route(nil); err == nil {
		t.Fatal("expected error for nil plan")
	}

	res, err := r.Route(map[string]any{})
	if err != nil || len(res.WorkstreamIDs) != 0 || len(res.TaskAssignments) != 0 {
		t.Fatalf("expected empty result for plan without workstreams, got res=%+v err=%v", res, err)
	}

	if _, err := r.Route(map[string]any{"workstreams": "not-a-list"}); err == nil {
		t.Fatal("expected error for non-list workstreams")
	}

	plan := map[string]any{
		"workstreams": []any{
			"not-a-map",
			map[string]any{objects.FieldKeyID: "WS-NO-TASKS"},
			map[string]any{objects.FieldKeyID: "WS-BAD-TASKS", "tasks": "not-a-list"},
			map[string]any{
				objects.FieldKeyID: "WS-VALID",
				"tasks": []any{
					"not-a-task-map",
					map[string]any{objects.FieldKeyID: ""},
					map[string]any{
						objects.FieldKeyID:                 "T-DIRECT",
						objects.FieldKeyAssigneePersonaRef: "  PER-ARCHITECT  ",
					},
					map[string]any{
						objects.FieldKeyID:   "T-TAG",
						objects.FieldKeyTags: []any{"other", "persona_ref:invalid", "persona_ref:PER-QA"},
					},
					map[string]any{
						objects.FieldKeyID: "T-DEFAULT",
					},
				},
			},
		},
	}

	res, err = r.Route(plan)
	if err != nil {
		t.Fatalf("Route unexpected error: %v", err)
	}
	if len(res.WorkstreamIDs) != 3 {
		t.Fatalf("expected 3 workstreams, got %v", res.WorkstreamIDs)
	}
	if res.TaskAssignments["T-DIRECT"] != "PER-ARCHITECT" {
		t.Fatalf("expected PER-ARCHITECT, got %q", res.TaskAssignments["T-DIRECT"])
	}
	if res.TaskAssignments["T-TAG"] != "PER-QA" {
		t.Fatalf("expected PER-QA, got %q", res.TaskAssignments["T-TAG"])
	}
	if res.TaskAssignments["T-DEFAULT"] != objects.ConstPersonaDefaultAgent {
		t.Fatalf("expected default persona, got %q", res.TaskAssignments["T-DEFAULT"])
	}
}

type stubPlanDataSource struct {
	getErr     error
	groupErr   error
	createErr  error
	assignErr  error
	statusErr  error
	wakeErr    error
	scheduleEr error
}

func (s *stubPlanDataSource) GetBacklogItemsForPlan(_ context.Context, _ string) ([]string, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return []string{"BLI-1"}, nil
}

func (s *stubPlanDataSource) GroupBacklogItems(_ context.Context, items []string) ([][]string, error) {
	if s.groupErr != nil {
		return nil, s.groupErr
	}
	return [][]string{items}, nil
}

func (s *stubPlanDataSource) CreateAgentTask(_ context.Context, _ string, _ []string) (string, error) {
	if s.createErr != nil {
		return "", s.createErr
	}
	return "TASK-1", nil
}

func (s *stubPlanDataSource) AssignPersonaToTask(_ context.Context, _ string) (string, error) {
	if s.assignErr != nil {
		return "", s.assignErr
	}
	return "PER-CRAFTSMAN", nil
}

func (s *stubPlanDataSource) SetTaskStatus(_ context.Context, _, _ string) error {
	return s.statusErr
}

func (s *stubPlanDataSource) WakeAgent(_ context.Context, _, _ string) error {
	return s.wakeErr
}

func (s *stubPlanDataSource) ScheduleHourglassFlip(_ context.Context, _ string) error {
	return s.scheduleEr
}

func TestRouter_ErrorPathsAndNilContext(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	cases := []struct {
		name string
		ds   *stubPlanDataSource
		want string
	}{
		{"get_backlog", &stubPlanDataSource{getErr: boom}, "failed to get backlog items"},
		{"group_backlog", &stubPlanDataSource{groupErr: boom}, "failed to group backlog items"},
		{"create_task", &stubPlanDataSource{createErr: boom}, "failed to create agent task"},
		{"assign_persona", &stubPlanDataSource{assignErr: boom}, "failed to assign persona"},
		{"set_status", &stubPlanDataSource{statusErr: boom}, "failed to set task status"},
		{"wake_agent", &stubPlanDataSource{wakeErr: boom}, "failed to wake agent"},
		{"schedule_flip", &stubPlanDataSource{scheduleEr: boom}, "failed to schedule hourglass flip"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewRouter(nil, tc.ds)
			_, err := r.Route(context.Background(), "PRI-1")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}

	// Nil context falls back to system context cleanly.
	r := NewRouter(nil, &stubPlanDataSource{})
	var nilCtx context.Context
	res, err := r.Route(nilCtx, "PRI-1")
	if err != nil || len(res.AgentTaskIDs) != 1 || res.Assignments["TASK-1"] != "PER-CRAFTSMAN" {
		t.Fatalf("unexpected nil-ctx Route result: res=%+v err=%v", res, err)
	}
}

type failingDispatcher struct{ err error }

func (f failingDispatcher) Dispatch(_ context.Context, _ any) (any, error) {
	return nil, f.err
}

func TestAgentStage_ErrorPaths(t *testing.T) {
	t.Parallel()

	pctx := &Context{Ctx: context.Background(), Outcome: map[string]any{}}

	if _, err := AgentStage(AgentStageOptions{})(pctx, "p"); err == nil {
		t.Fatal("expected error for nil Dispatcher")
	}

	tbErr := errors.New("builder failed")
	stage := AgentStage(AgentStageOptions{
		Dispatcher: failingDispatcher{},
		TaskBuilder: func(_ *Context, _ any) (any, error) {
			return nil, tbErr
		},
	})
	if _, err := stage(pctx, "p"); !errors.Is(err, tbErr) {
		t.Fatalf("expected wrapped TaskBuilder error, got %v", err)
	}

	dispErr := errors.New("dispatch failed")
	stage2 := AgentStage(AgentStageOptions{Dispatcher: failingDispatcher{err: dispErr}})
	if _, err := stage2(pctx, "p"); !errors.Is(err, dispErr) {
		t.Fatalf("expected wrapped Dispatch error, got %v", err)
	}
}

func TestHyperScaleAndMetricsHelpers_EdgePaths(t *testing.T) {
	t.Parallel()

	h := NewHyperScaleOrchestrator(0)
	if h.MaxConcurrentAgents != 1 {
		t.Fatalf("expected clamped MaxConcurrentAgents=1, got %d", h.MaxConcurrentAgents)
	}
	if err := h.Orchestrate(context.Background(), nil, nil); err != nil {
		t.Fatalf("expected nil error for empty taskIDs, got %v", err)
	}
	if err := h.Orchestrate(context.Background(), []string{"T-1"}, nil); err == nil {
		t.Fatal("expected error for nil dispatchFn")
	}

	if got := truncateMetricLabel("abcdef", 3); got != "abc" {
		t.Fatalf("expected abc, got %q", got)
	}
	if got := truncateMetricLabel("abc", 0); got != "abc" {
		t.Fatalf("expected abc for max<=0, got %q", got)
	}
	if got := strutil.CutRunes("abcdef", 0); got != "" {
		t.Fatalf("expected empty for max<=0, got %q", got)
	}
	if got := strutil.CutRunes("abcdef", 3); got != "abc" {
		t.Fatalf("expected abc, got %q", got)
	}

	if resolveMetricsConfig(nil) != nil {
		t.Fatal("expected nil for nil MetricsConfig")
	}
	resolved := resolveMetricsConfig(&MetricsConfig{Sink: LoggerMetricsSink{}})
	if resolved == nil || resolved.Strategy == nil {
		t.Fatalf("expected defaulted Strategy, got %+v", resolved)
	}

	stages := []namedStage{{name: "s1"}}
	if got := prependMetricsResolveStage(stages, "k", nil); len(got) != 1 {
		t.Fatalf("expected unchanged stages for nil cfg, got %d", len(got))
	}
	if got := prependMetricsResolveStage(stages, "k", resolved); len(got) != 2 {
		t.Fatalf("expected prepended resolve stage, got %d", len(got))
	}
	if _, err := metricsResolvePreflight("k", nil)(&Context{Ctx: context.Background()}, "ok"); err != nil {
		t.Fatalf("unexpected preflight error for nil cfg: %v", err)
	}
}
