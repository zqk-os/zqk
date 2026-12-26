// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package capability

import (
	"context"
	"errors"
	"testing"
)

type failingPolicyCapability struct {
	name string
	desc string
	err  error
}

func (f failingPolicyCapability) Name() string        { return f.name }
func (f failingPolicyCapability) Description() string { return f.desc }
func (f failingPolicyCapability) EvaluatePolicy(_ context.Context, _ EvalContext) (bool, error) {
	return false, f.err
}

func TestDefaultRegistry_NilReceiverBoundary(t *testing.T) {
	t.Parallel()

	var nilReg *defaultRegistry

	if err := nilReg.Register(StaticCapability{CapName: "cap:a", Allow: true}); err == nil {
		t.Fatal("expected error registering on nil defaultRegistry")
	}
	if _, err := nilReg.Get("cap:a"); !errors.Is(err, ErrCapabilityNotFound) {
		t.Fatalf("expected ErrCapabilityNotFound on nil defaultRegistry, got %v", err)
	}
	if list := nilReg.List(); list != nil {
		t.Fatalf("expected nil list from nil defaultRegistry, got %+v", list)
	}
}

func TestAuthorize_PolicyEvaluationErrorFailsClosed(t *testing.T) {
	t.Parallel()

	reg := NewRegistry()
	sentinelErr := errors.New("policy backend unavailable")
	capItem := failingPolicyCapability{
		name: "tool:restricted",
		desc: "fails policy check with backend error",
		err:  sentinelErr,
	}
	if err := reg.Register(capItem); err != nil {
		t.Fatalf("register failing capability: %v", err)
	}

	err := Authorize(context.Background(), reg, "  tool:restricted  ", EvalContext{
		AgentID:        "agent-1",
		WorkspaceDir:   "/workspace",
		RequestedScope: map[string]string{"action": "write"},
	})
	if !errors.Is(err, ErrPolicyRejected) {
		t.Fatalf("expected ErrPolicyRejected, got %v", err)
	}
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected wrapped sentinel error, got %v", err)
	}

	// Nil context is permitted when capability policy evaluates cleanly.
	staticCap := StaticCapability{
		CapName:        "tool:static-desc",
		CapDescription: "static description text",
		Allow:          true,
	}
	if got := staticCap.Description(); got != "static description text" {
		t.Fatalf("expected description %q, got %q", "static description text", got)
	}
	if err := reg.Register(staticCap); err != nil {
		t.Fatalf("register static capability: %v", err)
	}
	// Pass context.TODO() and also exercise nil context branch in Authorize.
	var nilCtx context.Context
	if err := Authorize(nilCtx, reg, staticCap.Name(), EvalContext{}); err != nil {
		t.Fatalf("expected allow with nil context, got %v", err)
	}
}
