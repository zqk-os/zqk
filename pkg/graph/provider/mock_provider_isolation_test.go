package provider

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestMockStore_GetPersistPath_IsolatesLiveProjectRootInTests(t *testing.T) {
	store := &MockStore{}

	t.Run("empty_project_root_returns_empty_in_tests", func(t *testing.T) {
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		if got := store.getPersistPath(); got != "" {
			t.Fatalf("getPersistPath() = %q, want empty string under go test", got)
		}
	})

	t.Run("non_temp_live_project_root_returns_empty_in_tests", func(t *testing.T) {
		livePath := filepath.Join(string(filepath.Separator), "nonexistent-live-repo-root")
		t.Setenv(zqkenv.ProjectRoot().Name(), livePath)
		if got := store.getPersistPath(); got != "" {
			t.Fatalf("getPersistPath() = %q, want empty string for non-temp ZQK_PROJECT_ROOT under go test", got)
		}
	})

	t.Run("temp_dir_project_root_allows_isolated_persistence", func(t *testing.T) {
		tmpRoot := t.TempDir()
		t.Setenv(zqkenv.ProjectRoot().Name(), tmpRoot)
		want := filepath.Join(tmpRoot, paths.ProjectDataDir, paths.CacheDir, "mock_graph.json")
		if got := store.getPersistPath(); got != want {
			t.Fatalf("getPersistPath() = %q, want %q", got, want)
		}
	})
}
