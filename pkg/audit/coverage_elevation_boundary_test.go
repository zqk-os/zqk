package audit

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPolicyEngine_Validate_SkipsNilPolicyEntryAndReportsViolation(t *testing.T) {
	t.Parallel()

	allowEngine := &PolicyEngine{
		policies: []Policy{nil, noopPolicy{}},
	}
	rec := AuditRecord{
		ID:        "rec-nil-skip",
		Action:    "read",
		Target:    "node/1",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	if err := allowEngine.Validate(context.Background(), rec); err != nil {
		t.Fatalf("expected nil error when skipping nil policy entry, got %v", err)
	}

	denyEngine := &PolicyEngine{
		policies: []Policy{
			nil,
			&mockPolicy{
				name:    "POL-FAULT-302",
				isValid: func(AuditRecord) bool { return false },
			},
		},
	}
	err := denyEngine.Validate(context.Background(), rec)
	if err == nil {
		t.Fatal("expected PolicyViolationError from denying policy, got nil")
	}
	var violation *PolicyViolationError
	if !errors.As(err, &violation) || violation.PolicyName != "POL-FAULT-302" {
		t.Fatalf("expected PolicyViolationError for POL-FAULT-302, got %v", err)
	}
}

func TestAuditStream_Subscribe_LazyMapInitAndNilContext(t *testing.T) {
	t.Parallel()

	t.Run("zero-value stream initializes subscriber map", func(t *testing.T) {
		stream := &AuditStream{projectRoot: t.TempDir()}
		ctx, cancel := context.WithCancel(context.Background())

		ch := stream.Subscribe(ctx)
		rec := AuditRecord{ID: "rec-lazy-init", Action: "create", Target: "OBJ-1"}
		stream.Publish(ctx, rec)

		select {
		case got := <-ch:
			if got.ID != rec.ID {
				t.Fatalf("expected record ID %q, got %q", rec.ID, got.ID)
			}
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for published audit record")
		}

		cancel()
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("expected subscriber channel to close after cancel")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for subscriber channel to close")
		}
	})

	t.Run("nil context falls back to background and unsubscribes cleanly", func(t *testing.T) {
		stream := NewAuditStream(t.TempDir())
		ch := stream.Subscribe(nilContext)

		rec := AuditRecord{ID: "rec-nil-ctx", Action: "update", Target: "OBJ-2"}
		stream.Publish(context.Background(), rec)

		select {
		case got := <-ch:
			if got.ID != rec.ID {
				t.Fatalf("expected record ID %q, got %q", rec.ID, got.ID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for record on nil-context subscription")
		}

		var storedCancel context.CancelFunc
		stream.mu.RLock()
		for _, c := range stream.subscribers {
			storedCancel = c
		}
		stream.mu.RUnlock()
		if storedCancel == nil {
			t.Fatal("expected cancel func registered for subscriber")
		}
		storedCancel()

		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("expected channel closure after stored cancel invocation")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for nil-context subscriber channel to close")
		}

		stream.mu.RLock()
		remaining := len(stream.subscribers)
		stream.mu.RUnlock()
		if remaining != 0 {
			t.Fatalf("expected 0 subscribers after cleanup, got %d", remaining)
		}
	})
}
