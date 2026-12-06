package contextcmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestContextCmd_NilBlankAndNoteNewlineGuards(t *testing.T) {
	t.Parallel()

	if err := runSnapshot(nil, "s1", "p1", ""); err == nil {
		t.Fatal("expected error for nil command in runSnapshot")
	}
	cmd := &cobra.Command{Use: "snapshot"}
	if err := runSnapshot(cmd, "   ", "p1", ""); err == nil {
		t.Fatal("expected error for blank sessionID in runSnapshot")
	}
	if err := runSnapshot(cmd, "s1", "   ", ""); err == nil {
		t.Fatal("expected error for blank pageID in runSnapshot")
	}
	if err := runRecall(nil, "s1", "e1"); err == nil {
		t.Fatal("expected error for nil command in runRecall")
	}
	if err := runRecall(cmd, "   ", "e1"); err == nil {
		t.Fatal("expected error for blank sessionID in runRecall")
	}
	if err := runRecall(cmd, "s1", "   "); err == nil {
		t.Fatal("expected error for blank episodeID in runRecall")
	}

	got := sanitizeNote("line1\ninjected: true\r\nline3")
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("sanitizeNote must strip CR/LF, got %q", got)
	}
	if got != "line1 injected: true line3" {
		t.Fatalf("unexpected sanitized note: %q", got)
	}
}
