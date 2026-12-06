package cli

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCRUDHelpersNilSafety(t *testing.T) {
	if err := EnsureKindMatches(nil, "goal", nil); err == nil {
		t.Fatalf("EnsureKindMatches(nil) should return error")
	}
	if err := EnsureKindMatches(map[string]any{"kind": "other"}, "goal", nil); err == nil {
		t.Fatalf("EnsureKindMatches mismatch with nil logger should return error without panicking")
	}

	dir := t.TempDir()
	tmpPath := filepath.Join(dir, "tmp-spec.yaml")
	if err := fileutil.WriteFileAtomic(tmpPath, []byte("kind: goal\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().Bool("keep-file", false, "")
	CleanupSourceFile(cmd, tmpPath, nil)
	if fileutil.Exists(tmpPath) {
		t.Fatalf("expected temp file to be removed with nil logger")
	}
	// Missing file removal with nil logger must also not panic.
	CleanupSourceFile(cmd, tmpPath, nil)

	if msg := FormatCreateSuccessMessage(map[string]any{"id": "GOAL-1"}, "goal", "Goal", nil); msg == "" {
		t.Fatalf("FormatCreateSuccessMessage with nil logger returned empty")
	}
	if msg := FormatUpdateSuccessMessage("GOAL-1", false, "Goal", nil); msg == "" {
		t.Fatalf("FormatUpdateSuccessMessage with nil logger returned empty")
	}
	if msg := FormatDeleteSuccessMessage("GOAL-1", false, true, "Goal", nil); msg == "" {
		t.Fatalf("FormatDeleteSuccessMessage with nil logger returned empty")
	}
}
