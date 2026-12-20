package remote

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestNormalizeCloneURL_RejectsPathTraversalSlugs(t *testing.T) {
	badTargets := []string{
		"https://example.com/../../etc",
		"https://example.com/../escape.git",
		"https://example.com/org/..",
		"https://example.com/org/.",
		"github.com/../escape",
		"github.com/org/..",
		"github.com/org/.",
		"git@github.com:../escape.git",
		"https://example.com/org/bad\\repo",
	}

	for _, target := range badTargets {
		if _, slug, err := NormalizeCloneURL(target); err == nil {
			t.Errorf("NormalizeCloneURL(%q) unexpectedly succeeded with slug %q", target, slug)
		}
	}

	// Valid SCP-style git@ URL extracts clean org/repo slug without host prefix.
	url, slug, err := NormalizeCloneURL("git@github.com:zqk-os/refactor-swarm.git")
	if err != nil {
		t.Fatalf("unexpected error for valid git@ URL: %v", err)
	}
	if url != "git@github.com:zqk-os/refactor-swarm.git" || slug != "zqk-os/refactor-swarm" {
		t.Fatalf("got url=%q slug=%q", url, slug)
	}
}

func TestResolve_BlocksTraversalForceRemoveAndAllowsNilCtx(t *testing.T) {
	parent := t.TempDir()
	cacheDir := filepath.Join(parent, "cache")
	victimDir := filepath.Join(parent, "victim")
	if err := fileutil.MkdirAll(victimDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir victim: %v", err)
	}

	mock := &mockCloner{writeSpec: true}
	_, err := Resolve(nilContext, "https://example.com/../victim", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   mock,
		Force:    true,
		Timeout:  2 * time.Second,
	})
	if err == nil {
		t.Fatal("expected Resolve to reject traversal target")
	}
	if !fileutil.Exists(victimDir) {
		t.Fatal("victim directory outside cache root was deleted!")
	}

	// Valid target with nil ctx must succeed without panicking.
	manifest, err := Resolve(nilContext, "github.com/example/safe-swarm", ResolveOptions{
		CacheDir: cacheDir,
		Cloner:   mock,
		Timeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Resolve with nil ctx failed: %v", err)
	}
	if manifest != filepath.Join(cacheDir, "example", "safe-swarm", "swarm.yaml") {
		t.Fatalf("unexpected manifest path: %s", manifest)
	}
}
