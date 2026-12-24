package testenvroot

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
)

func assertPanicsOnRepoWrite(t *testing.T, label string, fn func() error) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Errorf("%s to repo process dir did not panic", label)
		}
	}()
	if err := fn(); err != nil {
		t.Errorf("%s returned error instead of panicking: %v", label, err)
	}
}

func TestOSWrappersPanicOnRepoWrite(t *testing.T) {
	repoRoot := paths.FindWorkspaceRoot(".")
	processDir := filepath.Join(repoRoot, paths.ProcessDir)
	targetFile := filepath.Join(processDir, "violation.txt")

	assertPanicsOnRepoWrite(t, "WriteFile", func() error {
		return WriteFile(targetFile, []byte("should panic"), 0644)
	})
	assertPanicsOnRepoWrite(t, "MkdirAll", func() error {
		return MkdirAll(filepath.Join(processDir, "new_violation"), 0755)
	})
}
