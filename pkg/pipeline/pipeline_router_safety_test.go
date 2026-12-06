package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPipelineRun_NilReceiverAndNilOutcomeMap(t *testing.T) {
	var nilPipe *Pipeline
	if _, err := nilPipe.Run(nil, "payload"); err == nil {
		t.Fatal("expected error for nil pipeline receiver")
	}

	p := NewBuilder("outcome_test", nil).
		AddStage("write_outcome", func(pctx *Context, payload any) (any, error) {
			pctx.Outcome["ok"] = true
			return payload, nil
		}).
		Build()

	ctx := &Context{Ctx: context.Background(), Outcome: nil}
	out, err := p.Run(ctx, "hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "hello" || ctx.Outcome["ok"] != true {
		t.Fatalf("expected outcome map initialized and populated, got out=%v outcome=%v", out, ctx.Outcome)
	}
}

func TestBuilderBuild_ClonesStagesSlice(t *testing.T) {
	b := NewBuilder("clone_test", nil).
		AddStage("s1", func(_ *Context, payload any) (any, error) {
			return payload.(int) + 1, nil
		})
	p1 := b.Build()

	b.AddStage("s2", func(_ *Context, payload any) (any, error) {
		return payload.(int) * 10, nil
	})
	p2 := b.Build()

	out1, err := p1.Run(nil, 1)
	if err != nil || out1 != 2 {
		t.Fatalf("p1 should remain unaffected by later AddStage; got out=%v err=%v", out1, err)
	}
	out2, err := p2.Run(nil, 1)
	if err != nil || out2 != 20 {
		t.Fatalf("p2 should run both stages; got out=%v err=%v", out2, err)
	}
}

func TestAddRetryStage_NegativeRetriesAndCanceledBackoff(t *testing.T) {
	sentinel := errors.New("transient")
	calls := 0
	p := NewBuilder("neg_retry", nil).
		AddRetryStage("s1", -3, 0, sentinel, func(_ *Context, _ any) (any, error) {
			calls++
			return nil, sentinel
		}).
		Build()

	if _, err := p.Run(nil, nil); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error with negative maxRetries, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected stage to execute once when maxRetries < 0, got %d", calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	pCancel := NewBuilder("cancel_retry", nil).
		AddRetryStage("s1", 3, time.Hour, sentinel, func(_ *Context, _ any) (any, error) {
			cancel()
			return nil, sentinel
		}).
		Build()

	if _, err := pCancel.RunWithContext(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during backoff, got %v", err)
	}
}

func TestRouterRoute_NilReceiverAndNilDataSource(t *testing.T) {
	var nilRouter *Router
	if _, err := nilRouter.Route(context.Background(), "PRI-1"); err == nil {
		t.Fatal("expected error for nil router")
	}

	r := NewRouter(nil, nil)
	if _, err := r.Route(context.Background(), "PRI-1"); err == nil {
		t.Fatal("expected error for nil PlanDataSource")
	}
}
