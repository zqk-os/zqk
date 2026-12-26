package kernelcas

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestKernelCAS_ContextCancellationAndDeadlineBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("runStages rejects already canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		committed := false
		err := RunCreate(ctx, nil, &Mutation{
			Kind: "audit_event",
			ID:   "AUD-CANCELED",
			CommitFn: func(context.Context) error {
				committed = true
				return nil
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if !strings.Contains(err.Error(), "context cancelled before commit") {
			t.Fatalf("expected cancelled-before-commit message, got %q", err.Error())
		}
		if committed {
			t.Fatal("CommitFn must not run when context is already canceled")
		}
	})

	t.Run("runStages rejects already expired deadline context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		committed := false
		err := RunUpdate(ctx, nil, &Mutation{
			Kind: "audit_event",
			ID:   "AUD-DEADLINE",
			CommitFn: func(context.Context) error {
				committed = true
				return nil
			},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if !strings.Contains(err.Error(), "deadline exceeded before commit") {
			t.Fatalf("expected deadline-exceeded message, got %q", err.Error())
		}
		if committed {
			t.Fatal("CommitFn must not run when deadline is already exceeded")
		}
	})

	t.Run("commit stage rejects context canceled during DECIDE", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		committed := false
		err := runStages(ctx, nil, KindUpdate, &Mutation{
			Kind:   "audit_event",
			ID:     "AUD-MID-CANCEL",
			Intent: IntentUpdateFields,
			CommitFn: func(context.Context) error {
				committed = true
				return nil
			},
		}, func(pctx *pipeline.Context, in *Mutation) error {
			ensureOutcome(pctx)
			pctx.Outcome[OutcomePlan] = PlanCasSync
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled in commit stage, got %v", err)
		}
		if committed {
			t.Fatal("CommitFn must not run after context canceled during DECIDE")
		}
	})
}

func TestKernelCAS_StagePayloadAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("ingestMutationStage falls back on invalid payload", func(t *testing.T) {
		t.Parallel()
		fallback := &Mutation{Kind: "audit_event", ID: "AUD-FALLBACK", Intent: IntentCreate}
		stage := ingestMutationStage(fallback)
		pctx := &pipeline.Context{}
		out, err := stage(pctx, "not-a-mutation")
		if err != nil {
			t.Fatalf("unexpected ingest fallback error: %v", err)
		}
		got, ok := out.(*Mutation)
		if !ok || got != fallback {
			t.Fatalf("expected fallback mutation pointer, got %#v", out)
		}
		if pctx.Outcome[OutcomeObjectID] != "AUD-FALLBACK" || pctx.Outcome[OutcomeIntent] != IntentCreate {
			t.Fatalf("unexpected ingest outcome: %+v", pctx.Outcome)
		}
	})

	t.Run("normalizeMutationStage rejects wrong type and blank intent", func(t *testing.T) {
		t.Parallel()
		pctx := &pipeline.Context{}
		if _, err := normalizeMutationStage(pctx, 12345); err == nil || !strings.Contains(err.Error(), "NORMALIZE expected *Mutation") {
			t.Fatalf("expected wrong type error, got %v", err)
		}
		if _, err := normalizeMutationStage(pctx, &Mutation{Kind: "audit_event", ID: "AUD-1", Intent: "   "}); err == nil || !strings.Contains(err.Error(), "intent required") {
			t.Fatalf("expected intent required error, got %v", err)
		}
	})

	t.Run("decideMutationStage rejects wrong type and propagates decide error", func(t *testing.T) {
		t.Parallel()
		decideErr := errors.New("decide invariant violated")
		stage := decideMutationStage(func(*pipeline.Context, *Mutation) error {
			return decideErr
		})
		pctx := &pipeline.Context{}
		if _, err := stage(pctx, "bad-payload"); err == nil || !strings.Contains(err.Error(), "DECIDE expected *Mutation") {
			t.Fatalf("expected DECIDE wrong type error, got %v", err)
		}
		if _, err := stage(pctx, &Mutation{Kind: "audit_event", ID: "AUD-1", Intent: IntentCreate}); !errors.Is(err, decideErr) {
			t.Fatalf("expected decide error propagation, got %v", err)
		}
	})

	t.Run("commitMutationStage rejects wrong type and propagates CommitFn error", func(t *testing.T) {
		t.Parallel()
		stage := commitMutationStage(context.Background())
		pctx := &pipeline.Context{Ctx: context.Background(), Outcome: map[string]any{OutcomePlan: PlanCasSync}}
		if _, err := stage(pctx, "bad-payload"); err == nil || !strings.Contains(err.Error(), "COMMIT expected *Mutation") {
			t.Fatalf("expected COMMIT wrong type error, got %v", err)
		}

		commitErr := errors.New("storage write failed")
		err := RunCreate(context.Background(), nil, &Mutation{
			Kind: "audit_event",
			ID:   "AUD-COMMIT-ERR",
			CommitFn: func(context.Context) error {
				return commitErr
			},
		})
		if !errors.Is(err, commitErr) {
			t.Fatalf("expected CommitFn error propagation, got %v", err)
		}
	})

	t.Run("RunErase defaults empty intent to IntentEraseLogical", func(t *testing.T) {
		t.Parallel()
		committed := false
		m := &Mutation{
			Kind: "audit_event",
			ID:   "AUD-ERASE-DEFAULT",
			CommitFn: func(ctx context.Context) error {
				if !IsCommit(ctx) {
					return errors.New("expected commit context flag")
				}
				committed = true
				return nil
			},
		}
		if err := RunErase(context.Background(), nil, m); err != nil {
			t.Fatalf("RunErase with default intent failed: %v", err)
		}
		if !committed {
			t.Fatal("expected CommitFn to execute")
		}
		if m.Intent != IntentEraseLogical {
			t.Fatalf("expected m.Intent=%q, got %q", IntentEraseLogical, m.Intent)
		}
	})
}
