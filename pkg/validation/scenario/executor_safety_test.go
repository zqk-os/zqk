package scenario

import (
	"context"
	"testing"
)

func TestExecutor_NilReceiverAndNilContextSafe(t *testing.T) {
	var nilExec *Executor
	res := nilExec.Run(context.TODO(), Scenario{
		Name: "nil-safe",
		Steps: []Step{
			{
				Name:    "regex-pass",
				Type:    StepTypeRegex,
				Target:  "hello world",
				Pattern: "hello",
			},
		},
	})
	if !res.Success {
		t.Fatalf("expected nil Executor.Run with nil/TODO ctx to succeed, got %+v", res)
	}
}

func TestExecutor_RejectsBlankCommandAndInvalidEnvKeys(t *testing.T) {
	exec := NewExecutor(nil)

	blankCmd := exec.Run(context.Background(), Scenario{
		Name: "blank-cmd",
		Steps: []Step{
			{
				Name:    "empty",
				Type:    StepTypeCommand,
				Command: "   ",
			},
		},
	})
	if blankCmd.Success {
		t.Fatalf("expected blank command to fail")
	}

	badEnvKey := exec.Run(context.Background(), Scenario{
		Name: "bad-env-key",
		Steps: []Step{
			{
				Name:    "bad-env",
				Type:    StepTypeCommand,
				Command: "echo",
				Args:    []string{"hi"},
				Env:     map[string]string{"BAD=KEY": "1"},
			},
		},
	})
	if badEnvKey.Success {
		t.Fatalf("expected env key with '=' to fail")
	}

	badEnvVal := exec.Run(context.Background(), Scenario{
		Name: "bad-env-val",
		Steps: []Step{
			{
				Name:    "bad-env-val",
				Type:    StepTypeCommand,
				Command: "echo",
				Args:    []string{"hi"},
				Env:     map[string]string{"GOOD_KEY": "val\x00nul"},
			},
		},
	})
	if badEnvVal.Success {
		t.Fatalf("expected env value with NUL byte to fail")
	}

	blankExists := exec.Run(context.Background(), Scenario{
		Name: "blank-exists",
		Steps: []Step{
			{
				Name:   "whitespace-target",
				Type:   StepTypeExists,
				Target: "   ",
			},
		},
	})
	if blankExists.Success {
		t.Fatalf("expected whitespace-only exists target to fail")
	}
}
