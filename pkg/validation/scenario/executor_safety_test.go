package scenario

import (
	"context"
	"strings"
	"testing"
)

func TestExecutor_NilCtxBlankCommandAndEnvSafety(t *testing.T) {
	t.Run("nil Executor receiver fails closed", func(t *testing.T) {
		var nilExec *Executor
		res := nilExec.Run(context.Background(), Scenario{Name: "nil-test"})
		if res.Success {
			t.Fatal("expected failure for nil Executor")
		}
		if len(res.StepResults) != 1 || !strings.Contains(res.StepResults[0].Error, "nil") {
			t.Fatalf("expected nil executor error, got %+v", res.StepResults)
		}
	})

	t.Run("nil context defaults to background without panicking", func(t *testing.T) {
		exec := NewExecutor(nil)
		//nolint:staticcheck // intentionally testing nil context safety
		res := exec.Run(nil, Scenario{
			Name: "nil-ctx",
			Steps: []Step{
				{Name: "empty-cmd", Type: StepTypeCommand, Command: "   "},
			},
		})
		if res.Success {
			t.Fatal("expected failure for blank command")
		}
		if len(res.StepResults) != 1 || !strings.Contains(res.StepResults[0].Error, "command cannot be empty") {
			t.Fatalf("expected empty command error, got %+v", res.StepResults)
		}
	})

	t.Run("whitespace exists target fails closed", func(t *testing.T) {
		exec := NewExecutor(nil)
		res := exec.Run(context.Background(), Scenario{
			Name: "blank-exists",
			Steps: []Step{
				{Name: "exists", Type: StepTypeExists, Target: "   "},
			},
		})
		if res.Success {
			t.Fatal("expected failure for whitespace exists target")
		}
	})
}
