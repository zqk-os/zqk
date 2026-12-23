package datacellregistry

import (
	"path/filepath"
	"runtime"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDescriptorCache_SymlinkDedupeAndAbsoluteRoot(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real-project")
	if err := fileutil.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	linkRoot := filepath.Join(base, "link-project")
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	if err := fileutil.Symlink(realRoot, linkRoot); err != nil {
		t.Fatalf("symlink creation failed: %v", err)
	}
	t.Cleanup(func() {
		InvalidateDescriptorReadModelCache(realRoot)
		InvalidateDescriptorReadModelCache(linkRoot)
	})

	c1 := descriptorCacheForProject(realRoot)
	c2 := descriptorCacheForProject(linkRoot)
	if c1 != c2 {
		t.Fatalf("expected symlinked project root to share cache entry (%p vs %p)", c1, c2)
	}
	if !filepath.IsAbs(c1.root) {
		t.Fatalf("expected canonical absolute root in cache entry, got %q", c1.root)
	}

	InvalidateDescriptorReadModelCache(linkRoot)
	c3 := descriptorCacheForProject(realRoot)
	if c3 == c1 {
		t.Fatalf("expected invalidation via symlink path to clear canonical cache entry")
	}
}

func TestWhitespaceProjectRootRejected(t *testing.T) {
	if _, err := DescriptorReadModelForProject("   ", 1); err == nil {
		t.Fatalf("expected error for whitespace projectRoot in DescriptorReadModelForProject")
	}
	if _, err := LoadDataCellDescriptors(" \t "); err == nil {
		t.Fatalf("expected error for whitespace projectRoot in LoadDataCellDescriptors")
	}
	if _, err := StreamKindNamesFromHighVolumeConfig(" \n "); err == nil {
		t.Fatalf("expected error for whitespace projectRoot in StreamKindNamesFromHighVolumeConfig")
	}
	// Should not panic or store blank keys.
	InvalidateDescriptorReadModelCache("   ")
	if c := descriptorCacheForProject("   "); c.root != "" {
		t.Fatalf("expected empty root for blank cache request, got %q", c.root)
	}
}
