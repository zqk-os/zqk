// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type projectRootMatchCase struct {
	name           string
	cmdLine        string
	requiredSubcmd string
	projectRoot    string
	wantMatch      bool
}

func exactProjectRootMatchCases(bin, envKey string) []projectRootMatchCase {
	return []projectRootMatchCase{
		{
			name:        "exact binary path under root/bin",
			cmdLine:     "/tmp/x/proj/bin/" + bin + " scheduler start --foreground",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "exact --project-root flag",
			cmdLine:     "/usr/local/bin/" + bin + " ambient daemon --project-root /tmp/x/proj",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "exact --project-root= flag with trailing slash",
			cmdLine:     "/usr/local/bin/" + bin + " ambient daemon --project-root=/tmp/x/proj/",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "exact --root flag",
			cmdLine:     "/usr/local/bin/" + bin + " scheduler service start --root /tmp/x/proj",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "exact --root= flag",
			cmdLine:     "/usr/local/bin/" + bin + " scheduler service start --root=/tmp/x/proj/",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "exact env prefix",
			cmdLine:     envKey + "=/tmp/x/proj /usr/local/bin/" + bin + " scheduler start --foreground",
			projectRoot: "/tmp/x/proj",
			wantMatch:   true,
		},
		{
			name:        "quoted path with spaces matches exact root",
			cmdLine:     "/usr/local/bin/" + bin + ` ambient daemon --project-root "/tmp/my workspace/proj"`,
			projectRoot: "/tmp/my workspace/proj",
			wantMatch:   true,
		},
	}
}

func isolatedProjectRootRejectCases(bin, envKey string) []projectRootMatchCase {
	return []projectRootMatchCase{
		{
			name:        "sibling prefix binary path must not match",
			cmdLine:     "/tmp/x/proj-2/bin/" + bin + " scheduler start --foreground",
			projectRoot: "/tmp/x/proj",
			wantMatch:   false,
		},
		{
			name:        "sibling prefix --project-root flag must not match",
			cmdLine:     "/usr/local/bin/" + bin + " scheduler start --foreground --project-root /tmp/x/proj-2",
			projectRoot: "/tmp/x/proj",
			wantMatch:   false,
		},
		{
			name:        "sibling prefix --root flag must not match",
			cmdLine:     "/usr/local/bin/" + bin + " scheduler service start --root /tmp/x/proj-2",
			projectRoot: "/tmp/x/proj",
			wantMatch:   false,
		},
		{
			name:        "sibling prefix env var must not match",
			cmdLine:     envKey + "=/tmp/x/proj-2 /usr/local/bin/" + bin + " scheduler start --foreground",
			projectRoot: "/tmp/x/proj",
			wantMatch:   false,
		},
		{
			name:        "ancestor root must not match child binary path",
			cmdLine:     "/Users/dev/subproj/bin/" + bin + " scheduler start --foreground",
			projectRoot: "/Users/dev",
			wantMatch:   false,
		},
		{
			name:        "ancestor root must not match ancestor bin with child --project-root",
			cmdLine:     "/Users/dev/bin/" + bin + " scheduler start --foreground --project-root /Users/dev/subproj",
			projectRoot: "/Users/dev",
			wantMatch:   false,
		},
		{
			name:        "ancestor root must not match child --project-root",
			cmdLine:     "/usr/local/bin/" + bin + " ambient daemon --project-root /Users/dev/subproj",
			projectRoot: "/Users/dev",
			wantMatch:   false,
		},
		{
			name:        "explicit --project-root overrides matching env var",
			cmdLine:     envKey + "=/tmp/x/proj /usr/local/bin/" + bin + " ambient daemon --project-root /tmp/x/proj-2",
			projectRoot: "/tmp/x/proj",
			wantMatch:   false,
		},
		{
			name:           "requiredSubcmd mismatch rejects even on exact root",
			cmdLine:        "/tmp/x/proj/bin/" + bin + " scheduler status",
			requiredSubcmd: "scheduler start --foreground",
			projectRoot:    "/tmp/x/proj",
			wantMatch:      false,
		},
		{
			name:        "empty root never matches",
			cmdLine:     "/tmp/x/proj/bin/" + bin + " scheduler start --foreground",
			projectRoot: "",
			wantMatch:   false,
		},
		{
			name:        "quoted sibling path with spaces must not match",
			cmdLine:     "/usr/local/bin/" + bin + ` ambient daemon --project-root "/tmp/my workspace/proj-2"`,
			projectRoot: "/tmp/my workspace/proj",
			wantMatch:   false,
		},
	}
}

func TestCmdLineBelongsToProjectRoot_ExactSiblingAndAncestorIsolation(t *testing.T) {
	t.Parallel()

	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()
	cases := append(exactProjectRootMatchCases(bin, envKey), isolatedProjectRootRejectCases(bin, envKey)...)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CmdLineBelongsToProjectRoot(tc.cmdLine, tc.requiredSubcmd, tc.projectRoot)
			if got != tc.wantMatch {
				t.Errorf("CmdLineBelongsToProjectRoot(%q, %q, %q) = %v, want %v", tc.cmdLine, tc.requiredSubcmd, tc.projectRoot, got, tc.wantMatch)
			}
		})
	}
}
