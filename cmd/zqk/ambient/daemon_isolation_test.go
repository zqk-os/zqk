package ambient

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAmbientCmdLineBelongsToProjectRoot_SiblingAndAncestorIsolation(t *testing.T) {
	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	cases := []struct {
		name      string
		cmdLine   string
		root      string
		wantMatch bool
	}{
		{
			name:      "exact --project-root matches",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " ambient daemon --project-root /tmp/x/proj",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact --project-root= matches",
			cmdLine:   "/usr/local/bin/" + bin + " ambient daemon --project-root=/tmp/x/proj/",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "sibling proj-2 must not match proj",
			cmdLine:   "/tmp/x/proj-2/bin/" + bin + " ambient daemon --project-root /tmp/x/proj-2",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "sibling proj-3 binary fallback must not match proj",
			cmdLine:   "/tmp/x/proj-3/bin/" + bin + " ambient daemon",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "exact binary fallback matches",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " ambient daemon",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "ancestor HOME must not match child project",
			cmdLine:   "/Users/alice/proj/bin/" + bin + " ambient daemon --project-root /Users/alice/proj",
			root:      "/Users/alice",
			wantMatch: false,
		},
		{
			name:      "ancestor HOME must not match HOME/bin with child --project-root",
			cmdLine:   "/Users/alice/bin/" + bin + " ambient daemon --project-root /Users/alice/proj",
			root:      "/Users/alice",
			wantMatch: false,
		},
		{
			name:      "exact env prefix matches",
			cmdLine:   envKey + "=/tmp/x/proj /usr/local/bin/" + bin + " ambient daemon",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "sibling env prefix must not match",
			cmdLine:   envKey + "=/tmp/x/proj-2 /usr/local/bin/" + bin + " ambient daemon",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ambientCmdLineBelongsToProjectRoot(tc.cmdLine, tc.root); got != tc.wantMatch {
				t.Errorf("ambientCmdLineBelongsToProjectRoot(%q, %q) = %v, want %v", tc.cmdLine, tc.root, got, tc.wantMatch)
			}
		})
	}
}
