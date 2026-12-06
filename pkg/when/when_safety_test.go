package when

import (
	"errors"
	"testing"
)

func TestWhen_NilCallbacksAndReceiversDoNotPanic(t *testing.T) {
	t.Parallel()

	// Nil Chain receiver
	var nilChain *Chain
	nilChain.Run()
	if sig := nilChain.Execute(); sig != FlowNone {
		t.Fatalf("expected FlowNone on nil Chain.Execute, got %v", sig)
	}

	// Nil cond and nil action in Chain
	When(nil).Then(nil).OrElseWhen(func() bool { return true }).Then(nil).AndReturn().Run()
	if sig := When(nil).Then(nil).OrElseWhen(func() bool { return true }).Then(nil).AndBreak().Execute(); sig != FlowBreak {
		t.Fatalf("expected FlowBreak even with nil action, got %v", sig)
	}

	// Nil ChainT receiver and nil callbacks
	var nilChainT *ChainT[int]
	if got := nilChainT.Run(); got != 0 {
		t.Fatalf("expected 0 on nil ChainT.Run, got %d", got)
	}
	if got := Result[int]().When(nil).Then(nil).OrElseWhen(func() bool { return true }).Then(nil).Run(); got != 0 {
		t.Fatalf("expected 0 on ChainT with nil action, got %d", got)
	}

	// TryResult nil callbacks
	v, err := Try(42, nil).Then(nil).Get()
	if err != nil || v != 42 {
		t.Fatalf("Try.Then(nil) = (%d, %v), want (42, nil)", v, err)
	}
	sentinel := errors.New("boom")
	v, err = Try(7, sentinel).UnlessErr(nil).OrElse(nil).Get()
	if !errors.Is(err, sentinel) || v != 7 {
		t.Fatalf("Try error with nil callbacks = (%d, %v), want (7, boom)", v, err)
	}

	// ErrChain nil callbacks
	if err := IfTrue(true).Then(nil).UnlessErr(nil).OrElse(nil).Err(); err != nil {
		t.Fatalf("IfTrue(true) with nil callbacks returned %v, want nil", err)
	}
	if err := IfTrue(false).Then(nil).OrElse(nil).Err(); err != nil {
		t.Fatalf("IfTrue(false) with nil OrElse returned %v, want nil", err)
	}
	if err := IfTrue(true).Then(func() error { return sentinel }).UnlessErr(nil).Err(); !errors.Is(err, sentinel) {
		t.Fatalf("IfTrue(true).UnlessErr(nil) = %v, want boom", err)
	}
}
