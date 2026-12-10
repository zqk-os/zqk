package systemcheck

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHandCASSystemCheck_SafetyAndDeterminism(t *testing.T) {
	t.Run("nil HandCASSystemCheckError does not panic", func(t *testing.T) {
		var nilErr *HandCASSystemCheckError
		if got := nilErr.Error(); got == "" {
			t.Fatal("expected non-empty error string for nil HandCASSystemCheckError")
		}
	})

	t.Run("whitespace kindDir or kind fails closed", func(t *testing.T) {
		if _, err := RunSystemCheckForHandCASAndDupIDs(context.Background(), "   ", "goal"); err == nil {
			t.Fatal("expected error for whitespace kindDir")
		}
		if _, err := RunSystemCheckForHandCASAndDupIDs(context.Background(), t.TempDir(), "   "); err == nil {
			t.Fatal("expected error for whitespace kind")
		}
	})

	t.Run("skips symlinks and directories and sorts duplicate entries deterministically", func(t *testing.T) {
		dir := t.TempDir()
		// Two duplicate pairs (IDs Z and A) to verify sorted duplicate order
		h1 := strings.Repeat("a", 64) + ".yaml"
		h2 := strings.Repeat("b", 64) + ".yaml"
		h3 := strings.Repeat("c", 64) + ".yaml"
		h4 := strings.Repeat("d", 64) + ".yaml"
		if err := fileutil.WriteFile(filepath.Join(dir, h1), []byte("id: GOAL-Z\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write h1: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, h2), []byte("id: GOAL-Z\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write h2: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, h3), []byte("id: GOAL-A\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write h3: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, h4), []byte("id: GOAL-A\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write h4: %v", err)
		}

		// Directory and symlink matching CAS hash regex must be skipped
		subDir := filepath.Join(dir, strings.Repeat("e", 64)+".yaml")
		if err := fileutil.EnsureDir(subDir); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		outside := filepath.Join(t.TempDir(), "secret.yaml")
		if err := fileutil.WriteFile(outside, []byte("no-id-content\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write outside: %v", err)
		}
		sym := filepath.Join(dir, strings.Repeat("f", 64)+".yaml")
		if err := os.Symlink(outside, sym); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		res, err := RunSystemCheckForHandCASAndDupIDs(context.Background(), dir, "goal")
		if err != nil {
			t.Fatalf("RunSystemCheckForHandCASAndDupIDs failed: %v", err)
		}
		if len(res.OrphanPaths) != 0 {
			t.Fatalf("expected symlink and dir to be skipped (0 orphans), got %v", res.OrphanPaths)
		}
		if len(res.Duplicates) != 2 {
			t.Fatalf("expected 2 duplicate entries, got %d", len(res.Duplicates))
		}
		if res.Duplicates[0].ObjectID != "GOAL-A" || res.Duplicates[1].ObjectID != "GOAL-Z" {
			t.Fatalf("expected sorted duplicate ObjectIDs [GOAL-A, GOAL-Z], got [%s, %s]",
				res.Duplicates[0].ObjectID, res.Duplicates[1].ObjectID)
		}
	})
}
