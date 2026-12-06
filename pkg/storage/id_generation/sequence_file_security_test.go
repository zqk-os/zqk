package id_generation

import (
	"strings"
	"testing"
)

func TestAllocateSequenceRange_RejectsPathTraversalPrefixes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		prefix string
	}{
		{name: "parent traversal", prefix: "/../../../tmp/pwn"},
		{name: "forward slash", prefix: "sub/AUD"},
		{name: "backslash", prefix: `sub\AUD`},
		{name: "double dot", prefix: "..AUD"},
		{name: "nul byte", prefix: "AUD\x00evil"},
		{name: "newline control char", prefix: "AUD\nevil"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := AllocateSequenceRange(dir, tc.prefix, 3, 1, 1, nil)
			if len(ids) != 0 {
				t.Fatalf("expected no IDs for %q, got %v", tc.prefix, ids)
			}
			if err == nil || !strings.Contains(err.Error(), "invalid sequence prefix") {
				t.Fatalf("expected invalid sequence prefix error for %q, got %v", tc.prefix, err)
			}
		})
	}
}
