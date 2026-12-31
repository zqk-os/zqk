package agentonboard

import (
	"fmt"
	"strings"
	"testing"
)

const grokBuildHostFollowUpCap = 8

func TestDefaultGrokBuildStopHooksJSON_UsesAutonomousContinuationBudget(t *testing.T) {
	if grokBuildMaxContinuations <= grokBuildHostFollowUpCap {
		t.Fatalf("Grok Build CAP seat budget %d must stay above the host follow-up cap %d", grokBuildMaxContinuations, grokBuildHostFollowUpCap)
	}

	text := DefaultGrokBuildStopHooksJSON()
	want := fmt.Sprintf("--max-continuations %d", grokBuildMaxContinuations)
	if !strings.Contains(text, want) {
		t.Fatalf("projected Grok Stop hook missing %q:\n%s", want, text)
	}
	capped := fmt.Sprintf("--max-continuations %d", grokBuildHostFollowUpCap)
	if strings.Contains(text, capped) {
		t.Fatalf("projected Grok Stop hook still caps the seat budget at the host follow-up limit:\n%s", text)
	}
}
