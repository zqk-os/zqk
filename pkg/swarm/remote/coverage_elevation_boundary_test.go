package remote

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolve_DefaultHomeCacheAndMissingHomeBoundary(t *testing.T) {
	t.Run("default_home_cache_dir", func(t *testing.T) {
		homeDir := t.TempDir()
		t.Setenv("HOME", homeDir)

		cloner := &stubCloner{
			fn: func(_ context.Context, _, destDir string) error {
				if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
					return err
				}
				return fileutil.WriteFile(filepath.Join(destDir, "swarm.yaml"), []byte("name: home-swarm\n"), paths.FilePerm644)
			},
		}

		gotPath, err := Resolve(context.Background(), "github.com/zqk-os/home-swarm", ResolveOptions{
			Cloner: cloner,
		})
		if err != nil {
			t.Fatalf("Resolve with default HOME cache failed: %v", err)
		}

		wantPath := filepath.Join(homeDir, paths.ProjectDataDir, "swarms", "cache", "zqk-os", "home-swarm", "swarm.yaml")
		if gotPath != wantPath {
			t.Fatalf("manifest path = %q, want %q", gotPath, wantPath)
		}
	})

	t.Run("missing_home_env_fails_closed", func(t *testing.T) {
		t.Setenv("HOME", "")

		_, err := Resolve(context.Background(), "github.com/zqk-os/home-swarm", ResolveOptions{
			Cloner: &stubCloner{},
		})
		if err == nil || !strings.Contains(err.Error(), "cannot resolve user home directory") {
			t.Fatalf("expected user home directory error, got %v", err)
		}
	})
}

func TestResolve_DefaultClonerAndFilesystemErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("nil_cloner_uses_default_git_cloner_with_cancelled_ctx", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := Resolve(ctx, "github.com/zqk-os/cancelled-swarm", ResolveOptions{
			CacheDir: t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "failed to clone remote swarm") {
			t.Fatalf("expected wrapped clone error with default cloner, got %v", err)
		}
	})

	t.Run("mkdir_all_fails_when_cache_root_is_regular_file", func(t *testing.T) {
		cacheFile := filepath.Join(t.TempDir(), "cache-file")
		if err := fileutil.WriteFile(cacheFile, []byte("not-a-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("write cache blocker file: %v", err)
		}

		_, err := Resolve(context.Background(), "github.com/zqk-os/blocked-swarm", ResolveOptions{
			CacheDir: cacheFile,
			Cloner:   &stubCloner{},
		})
		if err == nil || !strings.Contains(err.Error(), "failed to create cache directory") {
			t.Fatalf("expected cache directory creation error, got %v", err)
		}
	})

	t.Run("force_remove_all_fails_in_readonly_parent", func(t *testing.T) {
		cacheDir := t.TempDir()
		orgDir := filepath.Join(cacheDir, "zqk-os")
		destDir := filepath.Join(orgDir, "locked-swarm")
		if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir destDir: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(destDir, "swarm.yaml"), []byte("name: locked\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write swarm.yaml: %v", err)
		}

		if err := fileutil.Chmod(destDir, 0o555); err != nil {
			t.Fatalf("chmod destDir 0555: %v", err)
		}
		if err := fileutil.Chmod(orgDir, 0o555); err != nil {
			t.Fatalf("chmod orgDir 0555: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(orgDir, paths.DirPerm755); err != nil && !fileutil.IsNotExist(err) {
				t.Errorf("restore orgDir permissions: %v", err)
			}
			if err := fileutil.Chmod(destDir, paths.DirPerm755); err != nil && !fileutil.IsNotExist(err) {
				t.Errorf("restore destDir permissions: %v", err)
			}
		})

		_, err := Resolve(context.Background(), "github.com/zqk-os/locked-swarm", ResolveOptions{
			CacheDir: cacheDir,
			Cloner:   &stubCloner{},
			Force:    true,
		})
		if err == nil || !strings.Contains(err.Error(), "failed to clear existing swarm cache") {
			t.Fatalf("expected clear existing swarm cache error, got %v", err)
		}
	})
}
