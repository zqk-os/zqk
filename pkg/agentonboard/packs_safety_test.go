package agentonboard

import (
	"testing"
)

func TestWriteVendorPacks_BlocksVendorIDPathTraversal(t *testing.T) {
	root := t.TempDir()
	for _, badID := range []VendorID{
		"",
		"   ",
		".",
		"..",
		"../escape",
		"../../etc",
		"sub/dir",
		`sub\dir`,
		"vendor\x00evil",
	} {
		if _, err := WriteVendorPacks(root, []Vendor{{ID: badID, DisplayName: "bad"}}, false, true); err == nil {
			t.Fatalf("expected error for traversal vendor id %q", badID)
		}
	}
}

func TestWorkspaceFingerprint_OrderIndependent(t *testing.T) {
	root := t.TempDir()
	fp1 := WorkspaceFingerprint(root, "A", []DetectedVendor{
		{ID: VendorClaudeCode},
		{ID: VendorCline},
	})
	fp2 := WorkspaceFingerprint(root, "A", []DetectedVendor{
		{ID: VendorCline},
		{ID: VendorClaudeCode},
	})
	if fp1 != fp2 {
		t.Fatalf("expected order-independent WorkspaceFingerprint, got %q vs %q", fp1, fp2)
	}
}
