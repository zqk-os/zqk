package remote

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubCloner struct {
	fn func(ctx context.Context, cloneURL, destDir string) error
}

func (s *stubCloner) Clone(ctx context.Context, cloneURL, destDir string) error {
	return s.fn(ctx, cloneURL, destDir)
}

func TestIsRemoteTarget_BoundaryCases(t *testing.T) {
	existingFile := filepath.Join(t.TempDir(), "local.yaml")
	if err := fileutil.WriteFile(existingFile, []byte("ok"), paths.FilePerm644); err != nil {
		t.Fatalf("write local file: %v", err)
	}

	cases := []struct {
		target string
		want   bool
	}{
		{"", false},
		{existingFile, false},
		{"./relative/path", false},
		{"/abs/path/repo", false},
		{"~/home/repo", false},
		{"http://example.com/org/repo.git", true},
		{"https://github.com/org/repo", true},
		{"git@github.com:org/repo.git", true},
		{"ssh://git@github.com/org/repo.git", true},
		{"github.com/org/repo", true},
		{"github.com/org/repo with spaces", false},
		{"just-a-name", false},
	}

	for _, tc := range cases {
		if got := IsRemoteTarget(tc.target); got != tc.want {
			t.Errorf("IsRemoteTarget(%q) = %v, want %v", tc.target, got, tc.want)
		}
	}
}

func TestNormalizeCloneURL_BoundaryCases(t *testing.T) {
	if _, _, err := NormalizeCloneURL("   "); err == nil {
		t.Fatal("expected error for blank target")
	}
	if _, _, err := NormalizeCloneURL("github.com/only-two"); err == nil {
		t.Fatal("expected error for invalid host/org target")
	}

	// Single-segment URL (no slash after stripping prefix) hits len(parts) < 2 branch.
	url, slug, err := NormalizeCloneURL("git@github.com:solo.git")
	if err != nil {
		t.Fatalf("NormalizeCloneURL git@ solo: %v", err)
	}
	if url != "git@github.com:solo.git" || slug != "git@github.com:solo" {
		t.Fatalf("unexpected solo git@ result: url=%q slug=%q", url, slug)
	}

	// Host-relative already ending with .git
	url2, slug2, err := NormalizeCloneURL("github.com/acme/swarm.git")
	if err != nil {
		t.Fatalf("NormalizeCloneURL host-relative .git: %v", err)
	}
	if url2 != "https://github.com/acme/swarm.git" || slug2 != "acme/swarm" {
		t.Fatalf("unexpected host-relative .git result: url=%q slug=%q", url2, slug2)
	}
}

func TestResolve_EdgePaths(t *testing.T) {
	ctx := context.Background()

	// Invalid target
	if _, err := Resolve(ctx, "   ", ResolveOptions{CacheDir: t.TempDir()}); err == nil {
		t.Fatal("expected NormalizeCloneURL error")
	}

	// Default CacheDir resolved via UserHomeDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	manifestFromHome, err := Resolve(ctx, "github.com/acme/home-swarm", ResolveOptions{
		Cloner: &stubCloner{fn: func(_ context.Context, _ string, destDir string) error {
			if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
				return err
			}
			return fileutil.WriteFile(filepath.Join(destDir, "swarm.yaml"), []byte("name: home\n"), paths.FilePerm644)
		}},
	})
	if err != nil {
		t.Fatalf("Resolve with default CacheDir failed: %v", err)
	}
	if !strings.HasPrefix(manifestFromHome, fakeHome) {
		t.Fatalf("expected manifest under fake HOME %q, got %q", fakeHome, manifestFromHome)
	}

	// Cache hit without Force skips Cloner
	called := false
	cachedPath, err := Resolve(ctx, "github.com/acme/home-swarm", ResolveOptions{
		Cloner: &stubCloner{fn: func(_ context.Context, _, _ string) error {
			called = true
			return nil
		}},
	})
	if err != nil || called || cachedPath != manifestFromHome {
		t.Fatalf("expected cache hit without clone: path=%q called=%v err=%v", cachedPath, called, err)
	}

	// Force=true removes existing destDir and re-clones
	recloned := false
	_, err = Resolve(ctx, "github.com/acme/home-swarm", ResolveOptions{
		Force:   true,
		Timeout: 5 * time.Second,
		Cloner: &stubCloner{fn: func(_ context.Context, _, destDir string) error {
			recloned = true
			if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
				return err
			}
			return fileutil.WriteFile(filepath.Join(destDir, "swarm.yaml"), []byte("name: refreshed\n"), paths.FilePerm644)
		}},
	})
	if err != nil || !recloned {
		t.Fatalf("expected force re-clone: recloned=%v err=%v", recloned, err)
	}

	// MkdirAll failure when CacheDir is a regular file
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, err := Resolve(ctx, "github.com/acme/fail-mkdir", ResolveOptions{
		CacheDir: blockingFile,
		Cloner:   &stubCloner{fn: func(_ context.Context, _, _ string) error { return nil }},
	}); err == nil {
		t.Fatal("expected MkdirAll error when CacheDir is a file")
	}

	// Clone failure
	if _, err := Resolve(ctx, "github.com/acme/fail-clone", ResolveOptions{
		CacheDir: t.TempDir(),
		Cloner: &stubCloner{fn: func(_ context.Context, _, _ string) error {
			return errors.New("network unreachable")
		}},
	}); err == nil || !strings.Contains(err.Error(), "failed to clone remote swarm") {
		t.Fatalf("expected clone error, got %v", err)
	}

	// Clone succeeds without swarm.yaml
	if _, err := Resolve(ctx, "github.com/acme/no-manifest", ResolveOptions{
		CacheDir: t.TempDir(),
		Cloner: &stubCloner{fn: func(_ context.Context, _, destDir string) error {
			return fileutil.MkdirAll(destDir, paths.DirPerm755)
		}},
	}); err == nil || !strings.Contains(err.Error(), "does not contain a swarm.yaml") {
		t.Fatalf("expected missing swarm.yaml error, got %v", err)
	}

	// Default cloner (opts.Cloner == nil) with already-canceled context fails fast without network
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Resolve(canceledCtx, "github.com/acme/canceled", ResolveOptions{
		CacheDir: t.TempDir(),
	}); err == nil {
		t.Fatal("expected error with default cloner on canceled context")
	}
}
