package paths

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestMustNotDestroyProjectRoot_BlocksAncestorsAndWhitespace(t *testing.T) {
	proj := "/test/project/root"

	blocked := []string{
		"/",
		"/test",
		"/test/project",
		"/test/project/root",
		"   ",
	}
	for _, target := range blocked {
		if err := MustNotDestroyProjectRoot(proj, target); err == nil {
			t.Errorf("expected error for dangerous target %q", target)
		}
	}
	if err := MustNotDestroyProjectRoot("   ", "/test/project/root/sub"); err == nil {
		t.Fatal("expected error for whitespace-only projectRoot")
	}
	if err := MustNotDestroyProjectRoot(proj, "/test/project/root/sub"); err != nil {
		t.Fatalf("expected safe subfolder to pass, got %v", err)
	}
	if err := MustNotDestroyProjectRoot(proj, "/test/project/root-other"); err != nil {
		t.Fatalf("expected sibling directory to pass, got %v", err)
	}
}

func TestAddPathAlias_ConcurrentNoLostUpdates(t *testing.T) {
	root := t.TempDir()
	const n = 24
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		idx := i
		goroutinelabels.NewGoroutine("paths-test-alias", "concurrent AddPathAlias").StartSimple(func() {
			defer wg.Done()
			AddPathAlias(root, fmt.Sprintf("alias_%d", idx), fmt.Sprintf("dir/%d", idx))
		})
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		key := fmt.Sprintf("alias_%d", i)
		want := filepath.Clean(fmt.Sprintf("dir/%d", i))
		if got := GetPathAlias(root, key); got != want {
			t.Fatalf("lost update for %s: got %q want %q", key, got, want)
		}
	}
}

func TestEnsureUnixSocketDir_RejectsBlankPath(t *testing.T) {
	if err := EnsureUnixSocketDir(""); err == nil {
		t.Fatal("expected error for empty sockPath")
	}
	if err := EnsureUnixSocketDir("   "); err == nil {
		t.Fatal("expected error for whitespace-only sockPath")
	}
}

func TestAgentWorktreeDir_SanitizesTraversalTaskID(t *testing.T) {
	proj := t.TempDir()
	container := AgentWorktreeContainer(proj)

	for _, badID := range []string{"../../escape", "../sibling", "a/b/c", "..", "."} {
		got := AgentWorktreeDir(proj, badID)
		rel, err := filepath.Rel(container, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
			t.Errorf("taskID %q escaped container: container=%s got=%s rel=%s", badID, container, got, rel)
		}
	}
}
