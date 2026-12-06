package wal

import (
	"path/filepath"
	"testing"
)

func TestObjectWALRegistry_NormalizesEquivalentRootPaths(t *testing.T) {
	root := t.TempDir()
	variant1 := root + string(filepath.Separator)
	variant2 := filepath.Join(root, ".")

	w1, err := AcquireObjectWAL(root)
	if err != nil {
		t.Fatalf("AcquireObjectWAL(root): %v", err)
	}
	w2, err := AcquireObjectWAL(variant1)
	if err != nil {
		t.Fatalf("AcquireObjectWAL(variant1): %v", err)
	}
	w3, err := AcquireObjectWAL(variant2)
	if err != nil {
		t.Fatalf("AcquireObjectWAL(variant2): %v", err)
	}
	if w1 != w2 || w2 != w3 {
		t.Fatalf("expected equivalent root paths to share one ObjectWAL instance")
	}
	if got := ObjectWALRefCountForTest(variant1); got != 3 {
		t.Fatalf("expected ref count 3, got %d", got)
	}

	if err := ReleaseObjectWAL(variant2, w3); err != nil {
		t.Fatalf("ReleaseObjectWAL(variant2): %v", err)
	}
	if err := ReleaseObjectWAL(variant1, w2); err != nil {
		t.Fatalf("ReleaseObjectWAL(variant1): %v", err)
	}
	if err := ReleaseObjectWAL(root, w1); err != nil {
		t.Fatalf("ReleaseObjectWAL(root): %v", err)
	}
	if got := ObjectWALRefCountForTest(root); got != 0 {
		t.Fatalf("expected ref count 0 after full release, got %d", got)
	}
}

func TestWriteBehindOwner_NormalizesEquivalentRootPaths(t *testing.T) {
	root := t.TempDir()
	owner1 := "owner-1"
	owner2 := "owner-2"

	if !TryClaimWriteBehindOwner(root, owner1) {
		t.Fatalf("expected owner1 to claim root")
	}
	defer ReleaseWriteBehindOwner(root, owner1)

	if TryClaimWriteBehindOwner(root+string(filepath.Separator), owner2) {
		t.Fatalf("expected trailing-slash root variant not to allow second write-behind owner")
	}
	ReleaseWriteBehindOwner(filepath.Join(root, "."), owner1)
	if !TryClaimWriteBehindOwner(root, owner2) {
		t.Fatalf("expected owner2 to claim root after equivalent-path release")
	}
	ReleaseWriteBehindOwner(root, owner2)
}
