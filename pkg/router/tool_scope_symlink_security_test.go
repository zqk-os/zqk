package router

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestToolScope_ValidatePath_RejectsSymlinkEscapesAndBlockedTargets(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()

	// Legitimate file inside workspace.
	inWorkspace := filepath.Join(workspace, "safe.txt")
	if err := fileutil.WriteFile(inWorkspace, []byte("ok"), paths.FilePerm644); err != nil {
		t.Fatalf("write safe.txt: %v", err)
	}

	// Secret file outside workspace.
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := fileutil.WriteFile(outsideFile, []byte("secret"), paths.FilePerm644); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}

	// 1. Direct symlink escaping workspace.
	escapeLink := filepath.Join(workspace, "escape_link.txt")
	if err := fileutil.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatalf("symlink escapeLink: %v", err)
	}

	// 2. Symlinked directory escaping workspace for a non-existent new file.
	escapeDirLink := filepath.Join(workspace, "escape_dir")
	if err := fileutil.Symlink(outside, escapeDirLink); err != nil {
		t.Fatalf("symlink escapeDirLink: %v", err)
	}

	// 3. Dangling symlink pointing outside workspace.
	danglingLink := filepath.Join(workspace, "dangling_escape.txt")
	if err := fileutil.Symlink(filepath.Join(outside, "does_not_exist.txt"), danglingLink); err != nil {
		t.Fatalf("symlink danglingLink: %v", err)
	}

	// 4. In-workspace symlink pointing to a blocked pattern (.env).
	envFile := filepath.Join(workspace, ".env")
	if err := fileutil.WriteFile(envFile, []byte("SECRET=1"), paths.FilePerm644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	blockedLink := filepath.Join(workspace, "innocent_alias.txt")
	if err := fileutil.Symlink(envFile, blockedLink); err != nil {
		t.Fatalf("symlink blockedLink: %v", err)
	}

	scope := NewToolScope(workspace)

	if err := scope.ValidatePath(inWorkspace, true); err != nil {
		t.Fatalf("expected in-workspace file to pass, got %v", err)
	}
	if err := scope.ValidatePath(filepath.Join(workspace, "subdir", "new_file.go"), true); err != nil {
		t.Fatalf("expected non-existent in-workspace file to pass, got %v", err)
	}
	if err := scope.ValidatePath(escapeLink, false); !errors.Is(err, ErrOutOfScope) {
		t.Fatalf("expected ErrOutOfScope for escaping symlink, got %v", err)
	}
	if err := scope.ValidatePath(filepath.Join(escapeDirLink, "new_outside.txt"), true); !errors.Is(err, ErrOutOfScope) {
		t.Fatalf("expected ErrOutOfScope for new file under symlinked outside dir, got %v", err)
	}
	if err := scope.ValidatePath(danglingLink, true); !errors.Is(err, ErrOutOfScope) {
		t.Fatalf("expected ErrOutOfScope for dangling escaping symlink, got %v", err)
	}
	if err := scope.ValidatePath(blockedLink, false); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for symlink to .env, got %v", err)
	}
}
