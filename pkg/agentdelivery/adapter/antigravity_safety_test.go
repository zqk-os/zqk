package adapter

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
)

func TestAntigravityAdapter_NilReceiverAndNilContext(t *testing.T) {
	var nilAdapter *AntigravityAdapter
	if _, err := nilAdapter.Invoke(context.Background(), agentdelivery.SubagentInvocation{}); err == nil {
		t.Fatal("expected error for nil AntigravityAdapter receiver")
	}

	called := false
	a := NewAntigravityAdapter(func(ctx context.Context, typeName, role, prompt, model, workspace string) (string, error) {
		if ctx == nil {
			t.Error("expected non-nil context passed to caller")
		}
		called = true
		return "conv-1", nil
	})
	res, err := a.Invoke(context.TODO(), agentdelivery.SubagentInvocation{Prompt: "hello"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called || res.HTTPStatusCode != 200 {
		t.Fatalf("unexpected result: called=%v res=%+v", called, res)
	}
}
