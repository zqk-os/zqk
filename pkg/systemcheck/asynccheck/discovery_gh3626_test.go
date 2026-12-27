package asynccheck

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGH3626_ExtractObjectIDFromCASFile_IgnoresNestedIDLines(t *testing.T) {
	t.Parallel()
	const wantID = "ATK-1798389906206474000-5d5777ca"
	content := strings.Join([]string{
		"assignee_persona_ref: PER-COMMUNITY-SOFTWARE-ENGINEER",
		"description: |",
		"    Example envelope:",
		"    id: ATK-",
		"evidence:",
		"  - id: EVD-nested",
		"id: " + wantID,
		"kind: agent_task",
		"",
	}, "\n")
	casFile := filepath.Join(t.TempDir(), strings.Repeat("ab", 32)+".yaml")
	if err := fileutil.WriteFile(casFile, []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	logger := logging.GetLoggerFromProfile("system")
	if got := ExtractObjectIDFromFileWithContext(context.Background(), casFile, "agent_task", logger); got != wantID {
		t.Fatalf("CAS discovery id = %q, want top-level id %q", got, wantID)
	}
}
