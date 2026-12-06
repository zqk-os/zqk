package lifecycle

import (
	"path/filepath"
	"testing"
)

func TestLifecycleWALRegistry_CanonicalizesEquivalentRootPaths(t *testing.T) {
	root := t.TempDir()
	defer func() { _ = CloseLifecycleWAL(root) }()

	w1, err := GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL(root): %v", err)
	}
	w2, err := GetOrCreateLifecycleWAL(root + string(filepath.Separator))
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL(trailing slash): %v", err)
	}
	w3, err := GetOrCreateLifecycleWAL("  " + filepath.Join(root, ".") + "  ")
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL(dot): %v", err)
	}
	if w1 != w2 || w2 != w3 {
		t.Fatalf("expected equivalent root paths to share one LifecycleEventWAL instance")
	}

	if err := CloseLifecycleWAL(root + string(filepath.Separator)); err != nil {
		t.Fatalf("CloseLifecycleWAL(trailing slash): %v", err)
	}
	w4, err := GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL after close: %v", err)
	}
	if w4 == w1 {
		t.Fatalf("expected new LifecycleEventWAL instance after closing via equivalent path")
	}
}
