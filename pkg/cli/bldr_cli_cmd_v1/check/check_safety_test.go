package check

import (
	"strings"
	"testing"
)

func TestCheckResult_NilAndFeedbackSummary(t *testing.T) {
	t.Parallel()

	var nilRes *CheckResult
	if got := nilRes.Score(); got != 0 {
		t.Fatalf("nil CheckResult.Score() = %d, want 0", got)
	}
	if sum := nilRes.Summary(); !strings.Contains(sum, "Score: 0%") {
		t.Fatalf("nil CheckResult.Summary() unexpected: %s", sum)
	}

	res := NewCheckResult()
	res.feedback = append(res.feedback, "sync branch with origin/main")
	if sum := res.Summary(); !strings.Contains(sum, "Feedback:") || !strings.Contains(sum, "sync branch with origin/main") {
		t.Fatalf("expected feedback section in Summary(), got:\n%s", sum)
	}
}
