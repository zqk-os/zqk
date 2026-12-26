package pipeline

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

type boundaryDispatcher struct {
	fn func(ctx context.Context, payload any) (any, error)
}

func (d *boundaryDispatcher) Dispatch(ctx context.Context, payload any) (any, error) {
	return d.fn(ctx, payload)
}

func TestAgentStage_MapPayloadGraphExclusiveStateEnforcement(t *testing.T) {
	t.Parallel()

	pctx := &Context{Ctx: context.Background(), Outcome: make(map[string]any)}

	var seen map[string]any
	stage := AgentStage(AgentStageOptions{
		Dispatcher: &boundaryDispatcher{
			fn: func(_ context.Context, payload any) (any, error) {
				seen, _ = payload.(map[string]any)
				return payload, nil
			},
		},
	})

	out, err := stage(pctx, map[string]any{"task": "clean-kernel-work"})
	if err != nil {
		t.Fatalf("expected clean map payload to pass state plugin, got: %v", err)
	}
	if out == nil || seen["graph_exclusive_state_enforced"] != true {
		t.Fatalf("expected graph_exclusive_state_enforced=true, got: %+v", seen)
	}

	_, err = stage(pctx, map[string]any{"artifact": "/tmp/.gemini/brain/plan.md"})
	if err == nil || !strings.Contains(err.Error(), "AgentStage state tracking violation") {
		t.Fatalf("expected state tracking violation error, got: %v", err)
	}
}

type blockingTaskExecutor struct {
	started chan struct{}
}

func (b *blockingTaskExecutor) Execute(ctx context.Context, _ *TaskSession, _ *Node, _ map[string]string) (string, error) {
	select {
	case <-b.started:
	default:
		close(b.started)
	}
	<-ctx.Done()
	return "", ctx.Err()
}

func TestDAGAndDAGExecutor_BoundaryGuards(t *testing.T) {
	t.Parallel()

	var nilDAG *DAG
	if ready := nilDAG.NextReady(); ready != nil {
		t.Fatalf("expected nil NextReady on nil DAG, got %v", ready)
	}
	if total, done, inProg := nilDAG.counts(); total != 0 || done != 0 || inProg != 0 {
		t.Fatalf("expected zero counts on nil DAG, got %d/%d/%d", total, done, inProg)
	}

	emptyDAG := NewDAG()
	if emptyDAG.isReady("missing") {
		t.Fatal("expected missing node not to be ready")
	}
	if emptyDAG.IsDone() {
		t.Fatal("expected empty DAG IsDone() == false")
	}
	if inputs := emptyDAG.GetInputs("missing"); len(inputs) != 0 {
		t.Fatalf("expected empty inputs for missing node, got %v", inputs)
	}

	exec := NewDAGExecutor(&blockingTaskExecutor{started: make(chan struct{})})
	var nilCtx context.Context
	if err := exec.Execute(nilCtx, emptyDAG); err != nil {
		t.Fatalf("expected Execute(nil, emptyDAG) to succeed via background ctx, got %v", err)
	}

	// Deterministic context cancellation while a node is blocked.
	started := make(chan struct{})
	cancelExec := NewDAGExecutor(&blockingTaskExecutor{started: started})
	dag := NewDAG()
	dag.AddNode(&Node{ID: "blocking-node"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test.dag_exec_cancel", "run DAGExecutor until canceled").
		WithContext(ctx).
		StartSimple(func() {
			errCh <- cancelExec.Execute(ctx, dag)
		})
	<-started
	cancel()

	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from DAGExecutor.Execute, got %v", err)
	}
}

type boundaryIdleDetector struct {
	mu       sync.Mutex
	markedCh chan struct{}
	marked   bool
}

func (d *boundaryIdleDetector) IsIdle(_ context.Context, _ string) (bool, error) {
	return true, nil
}

func (d *boundaryIdleDetector) MarkActive(_ context.Context, _ string) error {
	d.mu.Lock()
	if !d.marked {
		d.marked = true
		close(d.markedCh)
	}
	d.mu.Unlock()
	return errors.New("mark active error")
}

type failingChatResponder struct{}

func (failingChatResponder) Engage(_ context.Context, _ string, _ string) error {
	return errors.New("engage error")
}

func TestIdlePreventionMiddleware_DefaultThresholdAndSwallowedErrors(t *testing.T) {
	t.Parallel()

	pctx := &Context{Ctx: context.Background(), Outcome: make(map[string]any)}

	// IdleThreshold <= 0 falls back to 5m default and executes wrapped stage cleanly.
	defaultStage := IdlePreventionMiddleware("agent-default", IdlePreventionOptions{
		Detector:      &boundaryIdleDetector{markedCh: make(chan struct{})},
		Responder:     failingChatResponder{},
		IdleThreshold: 0,
	}, func(_ *Context, payload any) (any, error) {
		return payload, nil
	})
	if out, err := defaultStage(pctx, "ok"); err != nil || out != "ok" {
		t.Fatalf("expected ok with default threshold, got out=%v err=%v", out, err)
	}

	// Engage and MarkActive errors are logged/swallowed without crashing stage execution.
	markedCh := make(chan struct{})
	errStage := IdlePreventionMiddleware("agent-err", IdlePreventionOptions{
		Detector:      &boundaryIdleDetector{markedCh: markedCh},
		Responder:     failingChatResponder{},
		IdleThreshold: 2 * time.Millisecond,
	}, func(_ *Context, payload any) (any, error) {
		<-markedCh
		return "recovered", nil
	})
	if out, err := errStage(pctx, "in"); err != nil || out != "recovered" {
		t.Fatalf("expected recovered stage output, got out=%v err=%v", out, err)
	}
}

type boundaryOrchStore struct {
	obj     map[string]any
	updated map[string]any
}

func (s *boundaryOrchStore) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return s.obj, nil
}

func (s *boundaryOrchStore) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, data map[string]any) error {
	s.updated = data
	return nil
}

type boundaryPlugin struct{}

func (boundaryPlugin) Name() string { return "boundary-plugin" }
func (boundaryPlugin) Execute(_ context.Context, p map[string]any) (map[string]any, error) {
	return p, nil
}
func (boundaryPlugin) Validate(_ context.Context, _ map[string]any) error { return nil }

func TestOrchestrator_NilPluginMapCanceledCtxAndEmptyStage(t *testing.T) {
	t.Parallel()

	// Zero-value Orchestrator lazily initializes plugins map in RegisterPlugin.
	bare := &Orchestrator{}
	bare.RegisterPlugin(boundaryPlugin{})
	if _, ok := bare.plugins["boundary-plugin"]; !ok {
		t.Fatal("expected RegisterPlugin to initialize nil plugins map")
	}

	store := &boundaryOrchStore{
		obj: map[string]any{
			objects.FieldKeyKind: "pipeline_execution",
		},
	}
	orch := NewOrchestrator(store)

	// Canceled context fails closed before reading store.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := orch.Advance(canceledCtx, nil, "PE-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Empty current_stage defaults to pending and advances to pre_processing.
	if err := orch.Advance(context.Background(), nil, "PE-1"); err != nil {
		t.Fatalf("unexpected Advance error: %v", err)
	}
	if store.updated[objects.FieldKeyCurrentStage] != "pre_processing" {
		t.Fatalf("expected next stage pre_processing, got %v", store.updated[objects.FieldKeyCurrentStage])
	}
}

type legacyOnlyMetricsSink struct {
	called int
}

func (s *legacyOnlyMetricsSink) RecordStage(_ context.Context, _, _ string, _ time.Duration, _ error) {
	s.called++
}

func TestPipeline_BoundaryMetricsAndRetryPaths(t *testing.T) {
	t.Parallel()

	logger := logging.NewLogger(io.Discard, logging.InfoLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))

	// LoggerMetricsSink skips empty bucket values cleanly.
	sink := LoggerMetricsSink{logger: logger}
	sink.RecordStageWithBuckets(context.Background(), "k", "s", time.Millisecond, nil, map[string]string{
		"empty_val":     "",
		"pipeline_kind": "ignored",
		"valid":         "ok",
	})

	// Non-bucketing MetricsSink exercises fallback RecordStage path and nil ctx.Ctx initialization.
	legacySink := &legacyOnlyMetricsSink{}
	pl := NewBuilder("legacy", logger).
		WithMetricsConfig(&MetricsConfig{Sink: legacySink, Strategy: NoopBucketing{}}).
		AddStage("step", func(_ *Context, p any) (any, error) { return p, nil }).
		Build()
	if out, err := pl.Run(&Context{Ctx: nil, Outcome: map[string]any{}}, "v"); err != nil || out != "v" {
		t.Fatalf("expected v with nil inner ctx, got out=%v err=%v", out, err)
	}
	if legacySink.called != 1 {
		t.Fatalf("expected legacy RecordStage called once, got %d", legacySink.called)
	}

	// AddRetryStage fails immediately when context is already canceled on entry.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	retryPl := NewBuilder("retry-canceled", logger).
		AddRetryStage("step", 2, time.Millisecond, errors.New("boom"), func(_ *Context, p any) (any, error) {
			return p, nil
		}).
		Build()
	if _, err := retryPl.stages[0].fn(&Context{Ctx: canceledCtx}, "in"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from retry stage, got %v", err)
	}
}

func TestProvisionObjectBranchStage_HelpersAndErrorPaths(t *testing.T) {
	t.Parallel()

	// extractProvisionTargetID covers *Envelope(string), *Envelope(map), and map[string]any.
	if got := extractProvisionTargetID(&Envelope{Payload: "BLI-ENV-1"}); got != "BLI-ENV-1" {
		t.Fatalf("unexpected envelope string ID: %q", got)
	}
	if got := extractProvisionTargetID(&Envelope{Payload: map[string]any{objects.FieldKeyID: "BLI-ENV-2"}}); got != "BLI-ENV-2" {
		t.Fatalf("unexpected envelope map ID: %q", got)
	}
	if got := extractProvisionTargetID(map[string]any{objects.FieldKeyID: "BLI-MAP-3"}); got != "BLI-MAP-3" {
		t.Fatalf("unexpected map ID: %q", got)
	}

	// formatObjectBranchName fallback for non-tsk/bli/hot prefix.
	branch, slug := formatObjectBranchName("OBJ-42")
	if branch != "task/tsk-obj-42" || slug != "tsk-obj-42" {
		t.Fatalf("unexpected branch/slug: %q / %q", branch, slug)
	}

	// releaseBranchLock handles missing value, wrong type, and release error.
	releaseBranchLock(context.Background())
	releaseBranchLock(context.WithValue(context.Background(), lockContextKey, "not-a-func"))
	releaseBranchLock(context.WithValue(context.Background(), lockContextKey, func() error {
		return errors.New("release failed")
	}))

	// resolveBaseAnchor covers nil reader, reader error, and cyclic references.
	if anchor, err := resolveBaseAnchor(context.Background(), nil, "TSK-1"); err != nil || anchor != "main" {
		t.Fatalf("expected main for nil reader, got anchor=%q err=%v", anchor, err)
	}
	readErr := errors.New("read failed")
	if _, err := resolveBaseAnchor(context.Background(), func(context.Context, string) (map[string]any, error) {
		return nil, readErr
	}, "TSK-1"); !errors.Is(err, readErr) {
		t.Fatalf("expected readErr, got %v", err)
	}
	cyclicObjs := map[string]map[string]any{
		"A": {objects.FieldKeyKind: "task", objects.FieldKeyBacklogItemRef: "B"},
		"B": {objects.FieldKeyKind: "backlog_item", objects.FieldKeyWorkstreamRef: "A"},
	}
	if anchor, err := resolveBaseAnchor(context.Background(), func(_ context.Context, id string) (map[string]any, error) {
		return cyclicObjs[id], nil
	}, "A"); err != nil || anchor != "main" {
		t.Fatalf("expected main on cyclic reference, got anchor=%q err=%v", anchor, err)
	}
}

func TestProvisionObjectBranchStage_StageFailureBranches(t *testing.T) {
	t.Parallel()

	// 1. TryLock returns an error.
	lockErr := errors.New("lock backend unavailable")
	stage1 := ProvisionObjectBranchStage(ProvisionObjectBranchOptions{
		ProjectRoot: t.TempDir(),
		TryLock: func(context.Context, string) (func() error, bool, error) {
			return nil, false, lockErr
		},
	})
	if _, err := stage1(&Context{Ctx: context.Background()}, "TSK-1"); !errors.Is(err, lockErr) {
		t.Fatalf("expected lockErr, got %v", err)
	}

	// 2. ObjectReader fails after acquiring lock -> lock is released and error returned.
	released := false
	readerErr := errors.New("missing object")
	stage2 := ProvisionObjectBranchStage(ProvisionObjectBranchOptions{
		ProjectRoot: t.TempDir(),
		TryLock: func(context.Context, string) (func() error, bool, error) {
			return func() error { released = true; return nil }, true, nil
		},
		ObjectReader: func(context.Context, string) (map[string]any, error) {
			return nil, readerErr
		},
	})
	if _, err := stage2(&Context{Ctx: context.Background()}, "TSK-2"); !errors.Is(err, readerErr) || !released {
		t.Fatalf("expected readerErr with lock released, got err=%v released=%v", err, released)
	}

	// 3. Worktree provisioning fails in non-git dir -> lock is released and error returned.
	releasedWorktree := false
	stage3 := ProvisionObjectBranchStage(ProvisionObjectBranchOptions{
		ProjectRoot: t.TempDir(),
		TryLock: func(context.Context, string) (func() error, bool, error) {
			return func() error { releasedWorktree = true; return nil }, true, nil
		},
		ObjectReader: func(context.Context, string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyKind: "hotfix"}, nil
		},
	})
	if _, err := stage3(&Context{Ctx: context.Background()}, "HOT-3"); err == nil || !releasedWorktree {
		t.Fatalf("expected worktree error with lock released, got err=%v released=%v", err, releasedWorktree)
	}
}

func TestRouter_InvalidPayloadGuardsAcrossAllStages(t *testing.T) {
	t.Parallel()

	r := NewRouter(nil, nil)
	pctx := &Context{Ctx: context.Background(), Outcome: make(map[string]any)}
	checked := 0
	for _, st := range r.pipeline.stages {
		if st.name == StageMetricsResolve {
			continue
		}
		if _, err := st.fn(pctx, "wrong-payload-type"); err == nil || !strings.Contains(err.Error(), "invalid payload type") {
			t.Fatalf("stage %q: expected invalid payload type error, got %v", st.name, err)
		}
		checked++
	}
	if checked != 4 {
		t.Fatalf("expected to verify 4 router stages, checked %d", checked)
	}
}
