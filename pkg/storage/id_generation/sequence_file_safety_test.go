package id_generation

import (
	"slices"
	"testing"
)

func TestAllocateSequenceRangeRejectsPathTraversalPrefixes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	badPrefixes := []string{
		"../escape",
		"sub/dir",
		`sub\dir`,
		"bad\x00prefix",
		"a..b",
	}
	for _, prefix := range badPrefixes {
		if _, err := AllocateSequenceRange(dir, prefix, 3, 1, 1, nil); err == nil {
			t.Fatalf("expected error for traversal prefix %q, got nil", prefix)
		}
	}

	ids, err := AllocateSequenceRange(dir, "AUD", 3, 1, 2, nil)
	if err != nil {
		t.Fatalf("valid prefix failed: %v", err)
	}
	if len(ids) != 2 || ids[0] != "AUD-001" || ids[1] != "AUD-002" {
		t.Fatalf("unexpected IDs: %v", ids)
	}
}

func TestListStrategiesReturnsSortedOrder(t *testing.T) {
	t.Parallel()
	names := ListStrategies()
	if !slices.IsSorted(names) {
		t.Fatalf("expected ListStrategies to be sorted, got %v", names)
	}
}
