package ops

import (
	"context"
	"testing"

	"github.com/spf13/cobra"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestRunLevelUp_NilAndEmptyArgsGuards(t *testing.T) {
	t.Parallel()

	if err := runLevelUp(nil, []string{"ASK-1"}); err == nil {
		t.Fatal("expected error for nil command")
	}
	cmd := &cobra.Command{Use: "level-up"}
	if err := runLevelUp(cmd, nil); err == nil {
		t.Fatal("expected error for empty args")
	}
	if err := runLevelUp(cmd, []string{"   "}); err == nil {
		t.Fatal("expected error for blank skill ID")
	}
	if got := loadSkillEvaluatorPrompt(nilContext, nil, nil); got != skillEvaluatorFallbackPrompt {
		t.Fatalf("expected fallback prompt for nil storage, got %q", got)
	}
}
