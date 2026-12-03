// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestShutdownCmdLineMatchesProject_SiblingAndAncestorIsolation(t *testing.T) {
	t.Parallel()

	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	cases := []struct {
		name      string
		cmdLine   string
		root      string
		wantMatch bool
	}{
		{
			name:      "exact root via --project-root flag",
			cmdLine:   "/usr/local/bin/" + bin + " ambient daemon --project-root /tmp/x/proj",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact root via --project-root= flag",
			cmdLine:   "/usr/local/bin/" + bin + " scheduler start --foreground --project-root=/tmp/x/proj/",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact root via env var",
			cmdLine:   envKey + "=/tmp/x/proj /usr/local/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "exact root via root/bin executable path",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " scheduler start --foreground",
			root:      "/tmp/x/proj",
			wantMatch: true,
		},
		{
			name:      "sibling prefix --project-root must not match",
			cmdLine:   "/usr/local/bin/" + bin + " scheduler start --foreground --project-root /tmp/x/proj-2",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "sibling prefix binary path must not match",
			cmdLine:   "/tmp/x/proj-2/bin/" + bin + " ambient daemon",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
		{
			name:      "ancestor root must not match child --project-root",
			cmdLine:   "/usr/local/bin/" + bin + " ambient daemon --project-root /Users/dev/subproj",
			root:      "/Users/dev",
			wantMatch: false,
		},
		{
			name:      "ancestor root must not match child binary path",
			cmdLine:   "/Users/dev/subproj/bin/" + bin + " scheduler start --foreground",
			root:      "/Users/dev",
			wantMatch: false,
		},
		{
			name:      "ancestor root must not match ancestor bin running child --project-root",
			cmdLine:   "/Users/dev/bin/" + bin + " daemon --project-root /Users/dev/subproj",
			root:      "/Users/dev",
			wantMatch: false,
		},
		{
			name:      "non-daemon command never matches even for exact root",
			cmdLine:   "/tmp/x/proj/bin/" + bin + " object list",
			root:      "/tmp/x/proj",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shutdownCmdLineMatchesProject(tc.cmdLine, tc.root); got != tc.wantMatch {
				t.Errorf("shutdownCmdLineMatchesProject(%q, %q) = %v, want %v", tc.cmdLine, tc.root, got, tc.wantMatch)
			}
		})
	}
}
