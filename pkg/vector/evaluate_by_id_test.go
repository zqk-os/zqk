package vector

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
)

func TestRegistry_EvaluateByID(t *testing.T) {
	t.Parallel()

	reg := NewRegistry(t.TempDir(), events.NewTopicBus(16))

	t.Run("unknown vector returns error", func(t *testing.T) {
		_, err := reg.EvaluateByID(context.Background(), "VEC-DOES-NOT-EXIST")
		if err == nil {
			t.Fatal("expected error for unknown vector ID, got nil")
		}
		if !strings.Contains(err.Error(), "VEC-DOES-NOT-EXIST") {
			t.Errorf("expected error to contain VEC-DOES-NOT-EXIST, got %q", err.Error())
		}
	})

	t.Run("known vector evaluates and updates only that vector", func(t *testing.T) {
		res, err := reg.EvaluateByID(context.Background(), "VEC-SECURITY")
		if err != nil {
			t.Fatalf("EvaluateByID failed: %v", err)
		}
		if res.VectorID != "VEC-SECURITY" {
			t.Fatalf("expected VEC-SECURITY, got %q", res.VectorID)
		}

		sec, ok := reg.Get("VEC-SECURITY")
		if !ok {
			t.Fatal("expected VEC-SECURITY to exist")
		}
		if sec.LastEvaluated.IsZero() {
			t.Fatal("expected VEC-SECURITY LastEvaluated to be set")
		}

		rel, ok := reg.Get("VEC-RELIABILITY")
		if !ok {
			t.Fatal("expected VEC-RELIABILITY to exist")
		}
		if !rel.LastEvaluated.IsZero() {
			t.Fatal("expected VEC-RELIABILITY LastEvaluated to remain zero")
		}
	})
}
