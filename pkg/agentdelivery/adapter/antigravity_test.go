package adapter

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
)

func TestAntigravityAdapter_Name(t *testing.T) {
	t.Parallel()
	ad := NewAntigravityAdapter(nil)
	if got := ad.Name(); got != "antigravity" {
		t.Fatalf("Name() = %q, want %q", got, "antigravity")
	}
}

func TestAntigravityAdapter_InvokeNilCaller(t *testing.T) {
	t.Parallel()
	ad := NewAntigravityAdapter(nil)
	_, err := ad.Invoke(context.Background(), agentdelivery.SubagentInvocation{
		Prompt: "do work",
	})
	if err == nil || !strings.Contains(err.Error(), "caller function not configured") {
		t.Fatalf("expected nil caller error, got: %v", err)
	}
}

func TestAntigravityAdapter_InvokeDefaults(t *testing.T) {
	t.Parallel()
	var gotType, gotRole, gotPrompt, gotModel, gotWorkspace string
	ad := NewAntigravityAdapter(func(_ context.Context, typeName, role, prompt, model, workspace string) (string, error) {
		gotType = typeName
		gotRole = role
		gotPrompt = prompt
		gotModel = model
		gotWorkspace = workspace
		return "conv-default-1", nil
	})

	res, err := ad.Invoke(context.Background(), agentdelivery.SubagentInvocation{
		Prompt: "execute task",
	})
	if err != nil {
		t.Fatalf("Invoke() unexpected error: %v", err)
	}
	if gotType != "self" || gotRole != "Subagent Worker" || gotPrompt != "execute task" || gotModel != "inherit" || gotWorkspace != "inherit" {
		t.Fatalf("defaults mismatch: type=%q role=%q prompt=%q model=%q workspace=%q", gotType, gotRole, gotPrompt, gotModel, gotWorkspace)
	}
	if res.HTTPStatusCode != 200 {
		t.Fatalf("HTTPStatusCode = %d, want 200", res.HTTPStatusCode)
	}
	wantDelivered := "antigravity:self:Subagent Worker (conv-default-1)"
	if res.DeliveredTo != wantDelivered {
		t.Fatalf("DeliveredTo = %q, want %q", res.DeliveredTo, wantDelivered)
	}
}

func TestAntigravityAdapter_InvokeExplicitFields(t *testing.T) {
	t.Parallel()
	var gotType, gotRole, gotPrompt, gotModel, gotWorkspace string
	ad := NewAntigravityAdapter(func(_ context.Context, typeName, role, prompt, model, workspace string) (string, error) {
		gotType = typeName
		gotRole = role
		gotPrompt = prompt
		gotModel = model
		gotWorkspace = workspace
		return "conv-explicit-2", nil
	})

	res, err := ad.Invoke(context.Background(), agentdelivery.SubagentInvocation{
		TypeName:  "research",
		Role:      "Codebase Auditor",
		Prompt:    "audit search package",
		Model:     "flash",
		Workspace: "share",
	})
	if err != nil {
		t.Fatalf("Invoke() unexpected error: %v", err)
	}
	if gotType != "research" || gotRole != "Codebase Auditor" || gotPrompt != "audit search package" || gotModel != "flash" || gotWorkspace != "share" {
		t.Fatalf("explicit fields mismatch: type=%q role=%q prompt=%q model=%q workspace=%q", gotType, gotRole, gotPrompt, gotModel, gotWorkspace)
	}
	wantDelivered := "antigravity:research:Codebase Auditor (conv-explicit-2)"
	if res.DeliveredTo != wantDelivered {
		t.Fatalf("DeliveredTo = %q, want %q", res.DeliveredTo, wantDelivered)
	}
}

func TestAntigravityAdapter_InvokeCallerError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("backend unavailable")
	ad := NewAntigravityAdapter(func(_ context.Context, _, _, _, _, _ string) (string, error) {
		return "", sentinel
	})

	_, err := ad.Invoke(context.Background(), agentdelivery.SubagentInvocation{
		Prompt: "failing task",
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected wrapped sentinel error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "antigravity invoke_subagent failed") {
		t.Fatalf("expected context prefix in error, got: %v", err)
	}
}
