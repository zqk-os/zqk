package idebridge

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAppendRequest_ErrorPaths(t *testing.T) {
	if _, err := AppendRequest(t.TempDir(), "   ", "", nil); err == nil {
		t.Fatal("expected error for empty command")
	}
	if _, err := AppendRequest("", "zqk.test", "", nil); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	// Blocked parent dir causes EnsureDir failure.
	blockerRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockerRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := AppendRequest(blockerRoot, "zqk.test", "", nil); err == nil {
		t.Fatal("expected EnsureDir error when .zqk is a file")
	}

	// Unmarshalable arg causes json.Marshal failure.
	if _, err := AppendRequest(t.TempDir(), "zqk.test", "", []any{func() {}}); err == nil {
		t.Fatal("expected json.Marshal error for func arg")
	}

	// Control JSONL path as directory causes OpenFile failure.
	dirRoot := t.TempDir()
	ctrlPath := ControlJSONLPath(dirRoot)
	if err := fileutil.MkdirAll(ctrlPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir control path: %v", err)
	}
	if _, err := AppendRequest(dirRoot, "zqk.test", "req-1", nil); err == nil {
		t.Fatal("expected OpenFile error when control path is a directory")
	}
}

func TestQueueWakeAttn_EmptyAndTruncation(t *testing.T) {
	root := t.TempDir()
	if !QueueWakeAttn(root, "   ") {
		t.Fatal("expected QueueWakeAttn with empty message to succeed using default text")
	}

	longMsg := strings.Repeat("a", maxWakeAttnRunes+25)
	if !QueueWakeAttn(root, longMsg) {
		t.Fatal("expected QueueWakeAttn with long message to succeed")
	}
	truncated := wakeAttnTruncation.Apply(longMsg, maxWakeAttnRunes)
	if !strings.HasSuffix(truncated, "…") {
		t.Fatalf("expected truncated string to end with ellipsis, got %q", truncated)
	}
}
