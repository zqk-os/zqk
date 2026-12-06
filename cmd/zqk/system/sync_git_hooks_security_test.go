package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSetGitHookEnabled_RejectsPathTraversal(t *testing.T) {
	root := t.TempDir()
	hooksDir := filepath.Join(root, ".git", "hooks")
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}
	outsideFile := filepath.Join(root, "important.txt")
	if err := fileutil.WriteFileAtomic(outsideFile, []byte("do not touch"), paths.FilePerm600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	for _, badHook := range []string{"   ", "../../important.txt", "../escape", "sub/pre-commit", `sub\pre-commit`, "pre-commit\x00"} {
		for _, enable := range []bool{false, true} {
			cmd := NewSyncGitHooksCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			err := setGitHookEnabled(cmd, hooksDir, badHook, enable)
			if err == nil || !strings.Contains(err.Error(), "invalid hook name") {
				t.Fatalf("hook=%q enable=%v expected invalid hook name error, got: %v", badHook, enable, err)
			}
		}
	}

	if !fileutil.Exists(outsideFile) {
		t.Fatal("outside file was unexpectedly renamed or removed")
	}
}
