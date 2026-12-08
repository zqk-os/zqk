// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package dna

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestLifecycle_NilGuardsAndTOCTOUTransition(t *testing.T) {
	t.Parallel()

	var nilLC *Lifecycle
	if nilLC.Phase() != "" {
		t.Fatalf("expected empty phase for nil lifecycle")
	}
	if nilLC.CanTransition("active") {
		t.Fatalf("expected CanTransition false for nil lifecycle")
	}
	nilLC.RegisterInvariantGate("active", nil)
	if err := nilLC.Transition(context.Background(), nil, "active"); err == nil {
		t.Fatalf("expected error for nil lifecycle transition")
	}

	// Registering a nil gate must not panic during Transition.
	lc := NewLifecycle("draft", map[string][]string{
		"draft": {"staged", "archived"},
	})
	lc.RegisterInvariantGate("staged", nil)
	if err := lc.Transition(context.Background(), nil, "staged"); err != nil {
		t.Fatalf("unexpected error with nil gate ignored: %v", err)
	}
	if lc.Phase() != "staged" {
		t.Fatalf("expected phase staged, got %q", lc.Phase())
	}

	// TOCTOU race: while gate for "staged" runs, another goroutine transitions "draft" -> "archived".
	// The first transition must re-check under Lock and fail instead of overwriting "archived".
	lc2 := NewLifecycle("draft", map[string][]string{
		"draft": {"staged", "archived"},
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	lc2.RegisterInvariantGate("staged", func(_ context.Context, _ any) error {
		close(entered)
		<-release
		return nil
	})

	var wg sync.WaitGroup
	var errA error
	goroutinelabels.NewGoroutine("dna_lifecycle_toctou", "test concurrent lifecycle transition").WithWaitGroup(&wg).StartSimple(func() {
		errA = lc2.Transition(context.Background(), nil, "staged")
	})

	<-entered
	if err := lc2.Transition(context.Background(), nil, "archived"); err != nil {
		t.Fatalf("expected archived transition to succeed: %v", err)
	}
	close(release)
	wg.Wait()

	if errA == nil {
		t.Fatalf("expected first transition to fail after concurrent state change")
	}
	if lc2.Phase() != "archived" {
		t.Fatalf("expected final phase archived, got %q", lc2.Phase())
	}
}

func TestMetaSchemaValidate_TypedNilAndMapStringStringAndBlankInterface(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var nilSchema *MetaSchema
	if err := nilSchema.Validate(ctx, map[string]any{}); err == nil {
		t.Fatalf("expected error on nil schema")
	}

	schema := NewMetaSchema("item", "1.0.0", []Plane{PlaneDraft}, []string{"title"})
	schema.RegisterDynamicInvariant(nil)
	schema.RegisterHook(nil)

	// Typed-nil pointer must return error, not panic or silently pass.
	var typedNil *mockEntity
	if err := schema.Validate(ctx, typedNil); err == nil {
		t.Fatalf("expected error for typed-nil entity")
	}

	// map[string]string previously panicked on reflect.Value.IsNil().
	if err := schema.Validate(ctx, map[string]string{"title": "hello"}); err != nil {
		t.Fatalf("expected valid map[string]string to pass, got %v", err)
	}
	if err := schema.Validate(ctx, map[string]string{"title": "   "}); err == nil {
		t.Fatalf("expected blank title in map[string]string to fail")
	}

	// map[string]any with blank string value previously bypassed isEmptyValue via reflect.Interface.
	if err := schema.Validate(ctx, map[string]any{"title": "   "}); err == nil {
		t.Fatalf("expected blank title in map[string]any to fail")
	}

	// Non-string map key must not panic in MapIndex.
	if err := schema.Validate(ctx, map[int]string{1: "hello"}); err == nil {
		t.Fatalf("expected non-string key map to fail required field check without panicking")
	}
}
