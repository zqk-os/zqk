package ossharness

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResumeBriefRenderIncludesHandoff(t *testing.T) {
	t.Parallel()
	brief := ResumeBrief{
		SeatID:           "oss-ollama",
		PersonaRef:       "PER-COMMUNITY-SOFTWARE-ENGINEER",
		ResumeFrom:       "claude-code",
		LeadPlanID:       "PRI-1",
		LeadPlanTitle:    "Ship the harness",
		AgentInstruction: "Implement the in-progress backlog item.",
		InProgress:       []BacklogRef{{ID: "BLI-1", Title: "Launch command"}},
		TaskID:           "BLI-1",
		PreparedContext:  "## Task\nWrite the launch command.",
		Steers:           []Steer{{EventID: "AFE-9", FromAgentID: "cursor-tpm", Summary: "sync with origin/main first"}},
		LastStatus:       &Status{AgentID: "claude-code", Timestamp: "2026-12-26T10:00:00Z", Message: "wrote discovery tests; next: seating"},
		OperatorPrompt:   "Keep commits small.",
	}
	out := brief.Render()
	for _, want := range []string{
		"PRI-1", "Ship the harness", "Implement the in-progress backlog item.",
		"BLI-1", "Launch command", "Write the launch command.",
		"AFE-9", "cursor-tpm", "sync with origin/main first",
		"claude-code", "wrote discovery tests; next: seating",
		"Keep commits small.", "oss-ollama",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered brief missing %q:\n%s", want, out)
		}
	}
	if brief.Empty() {
		t.Fatal("populated brief reported empty")
	}
}

func TestResumeBriefEmptyFallsBackToOrientation(t *testing.T) {
	t.Parallel()
	brief := ResumeBrief{SeatID: "oss-ollama"}
	if !brief.Empty() {
		t.Fatal("brief without plan, task, steers or status must be empty")
	}
	out := brief.Render()
	if !strings.Contains(out, "whats-next") {
		t.Fatalf("empty brief should point at whats-next orientation:\n%s", out)
	}
}

func TestResumeBriefClipsOversizedSteers(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 5000)
	brief := ResumeBrief{SeatID: "s", Steers: []Steer{{EventID: "AFE-1", Summary: long}}}
	if out := brief.Render(); len(out) > 3000 {
		t.Fatalf("steer summary not clipped: %d bytes", len(out))
	}
}

func TestResumeBriefRenderClipsLongStatusOnRuneBoundary(t *testing.T) {
	t.Parallel()
	long := "  " + strings.Repeat("é", maxStatusMessageBytes) + "  "
	out := ResumeBrief{SeatID: "oss-ollama", LastStatus: &Status{AgentID: "claude-code", Timestamp: "T0", Message: long}}.Render()

	_, body, found := strings.Cut(out, "(T0)\n")
	if !found {
		t.Fatalf("rendered brief lacks the last status header:\n%s", out)
	}
	msg := strings.SplitN(body, "\n", 2)[0]
	if !utf8.ValidString(msg) || !strings.HasSuffix(msg, "…") {
		t.Fatalf("clipped status is not valid UTF-8 ending in an ellipsis: %q", msg)
	}
	if got := len(strings.TrimSuffix(msg, "…")); got > maxStatusMessageBytes || got < maxStatusMessageBytes-1 {
		t.Fatalf("clipped status kept %d bytes, want %d (rune-aligned)", got, maxStatusMessageBytes)
	}
}
