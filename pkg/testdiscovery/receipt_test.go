package testdiscovery_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CRIT-1797480403687459000-4342b686: content-addressed pass receipts skip re-run
// unless --force; corrupt/missing cache fails open to execute.
func TestPassReceiptCache_HitMissAndForceBypass(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "leaf")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	src := filepath.Join(pkgDir, "leaf.go")
	if err := fileutil.WriteFile(src, []byte("package leaf\n\nfunc Value() int { return 1 }\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cachePath := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, "test_impact_receipts.json")
	cache := testdiscovery.LoadPassReceiptCache(cachePath)

	hash, err := testdiscovery.HashPackageContents(root, "pkg/leaf")
	if err != nil {
		t.Fatalf("HashPackageContents: %v", err)
	}
	if hash == "" {
		t.Fatal("expected non-empty content hash")
	}

	if cache.HasPassingReceipt("pkg/leaf", hash) {
		t.Fatal("expected miss before recording receipt")
	}

	if err := cache.RecordPass("pkg/leaf", hash, time.Unix(1_700_000_000, 0).UTC()); err != nil {
		t.Fatalf("RecordPass: %v", err)
	}
	if err := cache.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded := testdiscovery.LoadPassReceiptCache(cachePath)
	if !reloaded.HasPassingReceipt("pkg/leaf", hash) {
		t.Fatal("expected receipt hit after save/reload")
	}

	// Content change invalidates receipt.
	if err := fileutil.WriteFile(src, []byte("package leaf\n\nfunc Value() int { return 2 }\n"), paths.FilePerm600); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	newHash, err := testdiscovery.HashPackageContents(root, "pkg/leaf")
	if err != nil {
		t.Fatalf("HashPackageContents after change: %v", err)
	}
	if newHash == hash {
		t.Fatal("expected content hash to change after edit")
	}
	if reloaded.HasPassingReceipt("pkg/leaf", newHash) {
		t.Fatal("expected miss after content change")
	}
}

func TestPassReceiptCache_CorruptFileFailsOpen(t *testing.T) {
	root := t.TempDir()
	cachePath := filepath.Join(root, "broken.json")
	if err := fileutil.WriteFile(cachePath, []byte("{not-json"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt cache: %v", err)
	}
	cache := testdiscovery.LoadPassReceiptCache(cachePath)
	if cache.HasPassingReceipt("pkg/x", "abc") {
		t.Fatal("corrupt cache must fail open (no hit)")
	}
	hash, err := testdiscovery.HashPackageContents(root, "pkg/missing")
	if err != nil {
		t.Fatalf("missing package should still hash empty tree: %v", err)
	}
	_ = hash
}

func TestSelectPackagesToRun_SkipsCachedUnlessForce(t *testing.T) {
	root := t.TempDir()
	for _, pkg := range []string{"pkg/a", "pkg/b"} {
		dir := filepath.Join(root, filepath.FromSlash(pkg))
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", pkg, err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, "x.go"), []byte("package "+filepath.Base(pkg)+"\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", pkg, err)
		}
	}

	cache := testdiscovery.LoadPassReceiptCache("")
	hashA, err := testdiscovery.HashPackageContents(root, "pkg/a")
	if err != nil {
		t.Fatalf("hash a: %v", err)
	}
	if err := cache.RecordPass("pkg/a", hashA, time.Unix(1, 0).UTC()); err != nil {
		t.Fatalf("RecordPass: %v", err)
	}

	plan, err := testdiscovery.SelectPackagesToRun(root, []string{"pkg/a", "pkg/b"}, cache, false)
	if err != nil {
		t.Fatalf("SelectPackagesToRun: %v", err)
	}
	if len(plan.ToRun) != 1 || plan.ToRun[0] != "pkg/b" {
		t.Fatalf("expected only pkg/b to run, got %#v skipped=%#v", plan.ToRun, plan.SkippedCached)
	}
	if len(plan.SkippedCached) != 1 || plan.SkippedCached[0] != "pkg/a" {
		t.Fatalf("expected pkg/a skipped, got %#v", plan.SkippedCached)
	}

	forced, err := testdiscovery.SelectPackagesToRun(root, []string{"pkg/a", "pkg/b"}, cache, true)
	if err != nil {
		t.Fatalf("SelectPackagesToRun force: %v", err)
	}
	if len(forced.ToRun) != 2 {
		t.Fatalf("force should run all, got %#v", forced.ToRun)
	}
	if len(forced.SkippedCached) != 0 {
		t.Fatalf("force should not skip, got %#v", forced.SkippedCached)
	}
}
