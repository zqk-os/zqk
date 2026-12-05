package fileutil

import (
	"path/filepath"
	"testing"
)

func TestIsPathWithinDir(t *testing.T) {
	base := filepath.Join(t.TempDir(), "root")
	cases := []struct {
		name   string
		target string
		dir    string
		want   bool
	}{
		{name: "empty target", target: "", dir: base, want: false},
		{name: "empty dir", target: base, dir: "", want: false},
		{name: "same dir", target: base, dir: base, want: true},
		{name: "direct child", target: filepath.Join(base, "sub", "file.txt"), dir: base, want: true},
		{name: "parent traversal", target: filepath.Join(base, "..", "other"), dir: base, want: false},
		{name: "sibling prefix trick", target: base + "-sibling", dir: base, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPathWithinDir(tc.target, tc.dir); got != tc.want {
				t.Fatalf("IsPathWithinDir(%q, %q) = %v, want %v", tc.target, tc.dir, got, tc.want)
			}
		})
	}
}
