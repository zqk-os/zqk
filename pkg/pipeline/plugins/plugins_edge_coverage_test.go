package plugins

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

type failingWriter struct{ err error }

func (f failingWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

func TestAuditLoggingPlugin_EdgePaths(t *testing.T) {
	t.Parallel()

	p := NewAuditLoggingPlugin(nil)
	if p.Name() != "AuditLoggingPlugin" {
		t.Fatalf("unexpected Name: %q", p.Name())
	}
	out, err := p.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("Execute(nil): %v", err)
	}
	if err := p.Validate(context.Background(), out); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := p.Validate(context.Background(), map[string]any{"audit_logged": false}); err == nil {
		t.Fatal("expected Validate error when audit_logged is false")
	}

	pMarshal := NewAuditLoggingPlugin(failingWriter{})
	if _, err := pMarshal.Execute(context.Background(), map[string]any{"bad": make(chan int)}); err == nil || !strings.Contains(err.Error(), "marshal") {
		t.Fatalf("expected marshal error, got %v", err)
	}

	writeErr := errors.New("disk full")
	pWrite := NewAuditLoggingPlugin(failingWriter{err: writeErr})
	if _, err := pWrite.Execute(context.Background(), map[string]any{"k": "v"}); !errors.Is(err, writeErr) {
		t.Fatalf("expected wrapped write error, got %v", err)
	}
}

func TestGraphExclusiveStatePlugin_EdgePaths(t *testing.T) {
	t.Parallel()

	p := NewGraphExclusiveStatePlugin()
	if p.Name() != "GraphExclusiveStatePlugin" {
		t.Fatalf("unexpected Name: %q", p.Name())
	}
	out, err := p.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("Execute(nil): %v", err)
	}
	if err := p.Validate(context.Background(), out); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := p.Validate(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected Validate error when marker missing")
	}

	_, err = p.Execute(context.Background(), map[string]any{
		"nested": map[string]any{
			"path": "/tmp/.gemini/cache",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "nested.path") {
		t.Fatalf("expected nested.path violation, got %v", err)
	}
}

func TestInteractiveInstantiationPlugin_EdgePaths(t *testing.T) {
	t.Parallel()

	p := NewInteractiveInstantiationPlugin(nil)
	if p.Name() != "InteractiveInstantiationPlugin" {
		t.Fatalf("unexpected Name: %q", p.Name())
	}

	out, err := p.Execute(context.Background(), nil)
	if err != nil || len(out) != 0 {
		t.Fatalf("expected empty map for nil payload, got out=%v err=%v", out, err)
	}

	if _, err := p.Execute(context.Background(), map[string]any{
		objects.FieldKeyKind: "nonexistent_kind_xyz_999",
	}); err == nil {
		t.Fatal("expected error for unknown kind")
	}

	if err := p.Validate(context.Background(), map[string]any{"interactive_instantiation": "pending_user_input"}); err == nil {
		t.Fatal("expected Validate error for pending_user_input")
	}
	if err := p.Validate(context.Background(), map[string]any{"interactive_instantiation": "complete"}); err != nil {
		t.Fatalf("unexpected Validate error: %v", err)
	}
}

func TestPerformanceMetricsAndHydrationAndValidationPlugins_EdgePaths(t *testing.T) {
	t.Parallel()

	pm := NewPerformanceMetricsPlugin()
	if pm.Name() != "PerformanceMetricsPlugin" {
		t.Fatalf("unexpected Name: %q", pm.Name())
	}
	out, err := pm.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("PerformanceMetrics Execute(nil): %v", err)
	}
	if err := pm.Validate(context.Background(), out); err != nil {
		t.Fatalf("PerformanceMetrics Validate: %v", err)
	}
	if err := pm.Validate(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected error for missing performance_metrics")
	}
	if err := pm.Validate(context.Background(), map[string]any{"performance_metrics": map[string]any{}}); err == nil {
		t.Fatal("expected error for missing execution_started_at")
	}

	ch := NewContextHydrationPlugin()
	if ch.Name() != "ContextHydrationPlugin" {
		t.Fatalf("unexpected Name: %q", ch.Name())
	}
	out, err = ch.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("ContextHydration Execute(nil): %v", err)
	}
	if err := ch.Validate(context.Background(), out); err != nil {
		t.Fatalf("ContextHydration Validate: %v", err)
	}
	if err := ch.Validate(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected error for missing hydrated_context")
	}

	vp := NewValidationPlugin([]string{"req"})
	if vp.Name() != "ValidationPlugin" {
		t.Fatalf("unexpected Name: %q", vp.Name())
	}
	out, err = vp.Execute(context.Background(), nil)
	if err != nil || out["validation_status"] != "failed" {
		t.Fatalf("expected failed status for nil payload, got out=%v err=%v", out, err)
	}
	if err := vp.Validate(context.Background(), map[string]any{"validation_status": "failed"}); err == nil || !strings.Contains(err.Error(), "unknown validation error") {
		t.Fatalf("expected unknown validation error fallback, got %v", err)
	}
}
