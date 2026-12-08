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
	calls    int
	lastURL  string
	lastDest string
	hasDeadl bool
	fn       func(ctx context.Context, cloneURL, destDir string) error
}

func (s *stubCloner) Clone(ctx context.Context, cloneURL, destDir string) error {
	s.calls++
	s.lastURL = cloneURL
	s.lastDest = destDir
	_, s.hasDeadl = ctx.Deadline()
	if s.fn != nil {
		return s.fn(ctx, cloneURL, destDir)
	}
	return nil
}

func TestIsRemoteTarget_BoundaryCases(t *testing.T) {
	t.Parallel()

	tmpFile := filepath.Join(t.TempDir(), "local-swarm.yaml")
	if err := fileutil.WriteFile(tmpFile, []byte("name: local\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write local file: %v", err)
	}

	cases := []struct {
		name   string
		target string
		want   bool
	}{
		{name: "empty", target: "", want: false},
		{name: "existing_local_path", target: tmpFile, want: false},
		{name: "dot_prefix", target: "./swarms/demo", want: false},
		{name: "slash_prefix", target: "/abs/path/swarm", want: false},
		{name: "tilde_prefix", target: "~/swarms/demo", want: false},
		{name: "http_url", target: "http://example.com/org/repo", want: true},
		{name: "https_url", target: "https://github.com/org/repo.git", want: true},
		{name: "git_ssh_scp", target: "git@github.com:org/repo.git", want: true},
		{name: "ssh_scheme", target: "ssh://git@github.com/org/repo.git", want: true},
		{name: "host_org_repo", target: "github.com/org/repo", want: true},
		{name: "host_org_repo_with_space", target: "github.com/org/repo extra", want: false},
		{name: "single_segment", target: "local-name", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRemoteTarget(tc.target); got != tc.want {
				t.Fatalf("IsRemoteTarget(%q) = %v, want %v", tc.target, got, tc.want)
			}
		})
	}
}

func TestNormalizeCloneURL_BoundaryCases(t *testing.T) {
	t.Parallel()

	if _, _, err := NormalizeCloneURL("   "); err == nil {
		t.Fatal("expected error for blank target")
	}

	if _, _, err := NormalizeCloneURL("github.com/only-two"); err == nil {
		t.Fatal("expected error for host-relative target with <3 segments")
	}

	cases := []struct {
		target   string
		wantURL  string
		wantSlug string
	}{
		{
			target:   "https://github.com/zqk-os/sample-swarm.git",
			wantURL:  "https://github.com/zqk-os/sample-swarm.git",
			wantSlug: "zqk-os/sample-swarm",
		},
		{
			target:   "http://example.com/org/pack",
			wantURL:  "http://example.com/org/pack",
			wantSlug: "org/pack",
		},
		{
			target:   "git@github.com:org/repo.git",
			wantURL:  "git@github.com:org/repo.git",
			wantSlug: "git@github.com:org/repo",
		},
		{
			target:   "git@single-segment.git",
			wantURL:  "git@single-segment.git",
			wantSlug: "git@single-segment",
		},
		{
			target:   "ssh://git@github.com/org/repo.git",
			wantURL:  "ssh://git@github.com/org/repo.git",
			wantSlug: "org/repo",
		},
		{
			target:   "github.com/zqk-os/sample-swarm",
			wantURL:  "https://github.com/zqk-os/sample-swarm.git",
			wantSlug: "zqk-os/sample-swarm",
		},
		{
			target:   "github.com/zqk-os/sample-swarm.git",
			wantURL:  "https://github.com/zqk-os/sample-swarm.git",
			wantSlug: "zqk-os/sample-swarm",
		},
	}

	for _, tc := range cases {
		url, slug, err := NormalizeCloneURL(tc.target)
		if err != nil {
			t.Fatalf("NormalizeCloneURL(%q) unexpected error: %v", tc.target, err)
		}
		if url != tc.wantURL || slug != tc.wantSlug {
			t.Fatalf("NormalizeCloneURL(%q) = (%q, %q), want (%q, %q)", tc.target, url, slug, tc.wantURL, tc.wantSlug)
		}
	}
}

func TestResolve_CacheForceAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cacheDir := t.TempDir()

	// Invalid target propagates NormalizeCloneURL error.
	if _, err := Resolve(ctx, "invalid/only-two", ResolveOptions{CacheDir: cacheDir}); err == nil {
		t.Fatal("expected error for invalid target")
	}

	// First resolve clones and writes swarm.yaml.
	cloner := &stubCloner{
		fn: func(_ context.Context, _, destDir string) error {
			if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
				return err
			}
			return fileutil.WriteFile(filepath.Join(destDir, "swarm.yaml"), []byte("name: demo\n"), paths.FilePerm644)
		},
	}

	manifestPath, err := Resolve(ctx, "github.com/zqk-os/demo-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   cloner,
		Timeout:  0, // exercises default 30s timeout path
	})
	if err != nil {
		t.Fatalf("Resolve initial clone failed: %v", err)
	}
	if cloner.calls != 1 || !cloner.hasDeadl {
		t.Fatalf("expected 1 clone call with deadline, got calls=%d deadline=%v", cloner.calls, cloner.hasDeadl)
	}
	if !strings.HasSuffix(manifestPath, filepath.Join("zqk-os", "demo-swarm", "swarm.yaml")) {
		t.Fatalf("unexpected manifest path: %s", manifestPath)
	}

	// Second resolve without Force returns cached manifest without invoking cloner.
	cachedPath, err := Resolve(ctx, "github.com/zqk-os/demo-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   cloner,
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Resolve cached hit failed: %v", err)
	}
	if cachedPath != manifestPath || cloner.calls != 1 {
		t.Fatalf("expected cached hit without re-clone, calls=%d path=%s", cloner.calls, cachedPath)
	}

	// Force=true removes existing destination and re-clones.
	forcedPath, err := Resolve(ctx, "github.com/zqk-os/demo-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   cloner,
		Force:    true,
	})
	if err != nil {
		t.Fatalf("Resolve Force=true failed: %v", err)
	}
	if forcedPath != manifestPath || cloner.calls != 2 {
		t.Fatalf("expected Force=true re-clone, calls=%d", cloner.calls)
	}

	// Clone failure returns wrapped error.
	failCloner := &stubCloner{
		fn: func(_ context.Context, _, _ string) error {
			return errors.New("network unreachable")
		},
	}
	if _, err := Resolve(ctx, "github.com/zqk-os/fail-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   failCloner,
	}); err == nil || !strings.Contains(err.Error(), "failed to clone remote swarm") {
		t.Fatalf("expected wrapped clone error, got %v", err)
	}

	// Cloner succeeds but leaves no swarm.yaml -> missing manifest error.
	emptyCloner := &stubCloner{
		fn: func(_ context.Context, _, destDir string) error {
			return fileutil.MkdirAll(destDir, paths.DirPerm755)
		},
	}
	if _, err := Resolve(ctx, "github.com/zqk-os/empty-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   emptyCloner,
	}); err == nil || !strings.Contains(err.Error(), "does not contain a swarm.yaml") {
		t.Fatalf("expected missing swarm.yaml error, got %v", err)
	}
}
