package ontology

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestManager_DefensiveClonePreventsMutationAndDataRace(t *testing.T) {
	mgr := NewManager()

	inputProps := map[string]Property{
		"id": {Name: "id", Type: "string", Required: true},
	}
	ont := Ontology{
		ID:      "ont-1",
		Version: "1.0",
		Classes: map[string]Class{
			"goal": {Name: "goal", Properties: inputProps},
		},
	}
	if err := mgr.Register(ont); err != nil {
		t.Fatalf("Register error: %v", err)
	}

	// Mutating caller's original maps must not affect registered class.
	inputProps["extra"] = Property{Name: "extra", Type: "string", Required: true}
	delete(ont.Classes, "goal")

	if err := mgr.ValidateInstance("goal", map[string]any{"id": "G-1"}); err != nil {
		t.Fatalf("caller input mutation leaked into manager: %v", err)
	}

	// Mutating ResolveClass result must not affect subsequent callers.
	resolved, err := mgr.ResolveClass("goal")
	if err != nil {
		t.Fatalf("ResolveClass error: %v", err)
	}
	resolved.Properties["injected"] = Property{Name: "injected", Type: "string", Required: true}
	if err := mgr.ValidateInstance("goal", map[string]any{"id": "G-1"}); err != nil {
		t.Fatalf("ResolveClass mutation leaked into manager: %v", err)
	}

	// Concurrent Register / ResolveClass / mutate / ValidateInstance under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test", fmt.Sprintf("ontology-race-%d", idx)).StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				c, err := mgr.ResolveClass("goal")
				if err == nil && c.Properties != nil {
					c.Properties["scratch"] = Property{Name: "scratch", Required: true}
				}
				if valErr := mgr.ValidateInstance("goal", map[string]any{"id": "G-1"}); valErr != nil {
					t.Errorf("concurrent ValidateInstance failed: %v", valErr)
				}
				if regErr := mgr.Register(Ontology{
					ID: "ont-1",
					Classes: map[string]Class{
						"goal": {
							Name: "goal",
							Properties: map[string]Property{
								"id": {Name: "id", Type: "string", Required: true},
							},
						},
					},
				}); regErr != nil {
					t.Errorf("concurrent Register failed: %v", regErr)
				}
			}
		})
	}
	wg.Wait()
}

func TestContextualizer_CanceledContextAndWhitespaceFields(t *testing.T) {
	c := NewContextualizer(NewManager())

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Contextualize(canceledCtx, map[string]any{"kind": "goal", "id": "G-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if _, err := c.Contextualize(context.Background(), map[string]any{"kind": "   ", "id": "G-1"}); err == nil {
		t.Fatalf("expected error for whitespace-only kind")
	}
	if _, err := c.Contextualize(context.Background(), map[string]any{"kind": "goal", "id": " \t "}); err == nil {
		t.Fatalf("expected error for whitespace-only id")
	}
}
