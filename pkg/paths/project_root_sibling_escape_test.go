package paths

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadPersistedCurrentRoot_RejectsSiblingPrefixEscape(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workspace := filepath.Join(parent, "proj")
	siblingEvil := filepath.Join(parent, "proj-evil")

	if err := fileutil.MkdirAll(filepath.Join(workspace, ProjectDataDir), FilePerm755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(siblingEvil, ProjectDataDir), FilePerm755); err != nil {
		t.Fatalf("mkdir sibling: %v", err)
	}

	// Sibling directory whose path starts with workspace prefix ("proj-evil" starts with "proj")
	currentRootPath := filepath.Join(workspace, ProjectDataDir, CurrentRootFile)
	if err := fileutil.WriteFile(currentRootPath, []byte(siblingEvil+"\n"), FilePerm600); err != nil {
		t.Fatalf("write current_root: %v", err)
	}

	if got := ReadPersistedCurrentRoot(workspace); got != "" {
		t.Fatalf("ReadPersistedCurrentRoot accepted sibling prefix escape %q (workspace=%q)", got, workspace)
	}

	// Relative traversal to sibling must also be rejected
	if err := fileutil.WriteFile(currentRootPath, []byte("../proj-evil\n"), FilePerm600); err != nil {
		t.Fatalf("write relative current_root: %v", err)
	}
	if got := ReadPersistedCurrentRoot(workspace); got != "" {
		t.Fatalf("ReadPersistedCurrentRoot accepted relative sibling escape %q (workspace=%q)", got, workspace)
	}

	// Legitimate child project root inside workspace must succeed
	nested := filepath.Join(workspace, "subproj")
	if err := fileutil.MkdirAll(filepath.Join(nested, ProjectDataDir), FilePerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := fileutil.WriteFile(currentRootPath, []byte("subproj\n"), FilePerm600); err != nil {
		t.Fatalf("write valid current_root: %v", err)
	}
	if got := ReadPersistedCurrentRoot(workspace); got != nested {
		t.Fatalf("ReadPersistedCurrentRoot got %q, want %q", got, nested)
	}
}
