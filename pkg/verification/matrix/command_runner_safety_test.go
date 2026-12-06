// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package matrix

import (
	"context"
	"testing"
)

func TestBuildCommandArgv_PreservesSpacesAndBlocksArgInjection(t *testing.T) {
	pathWithFlag := "dir/my file --config=/evil.js"
	argv := buildCommandArgv("eslint --quiet {{file}} --out={{path}}", pathWithFlag)
	if len(argv) != 4 {
		t.Fatalf("expected 4 argv tokens (no whitespace splitting), got %d: %#v", len(argv), argv)
	}
	if argv[0] != "eslint" || argv[1] != "--quiet" {
		t.Fatalf("unexpected prefix args: %#v", argv)
	}
	if argv[2] != pathWithFlag {
		t.Fatalf("expected argv[2]=%q, got %q", pathWithFlag, argv[2])
	}
	if argv[3] != "--out="+pathWithFlag {
		t.Fatalf("expected argv[3]=%q, got %q", "--out="+pathWithFlag, argv[3])
	}
}

func TestCommandCheckRunner_NilGuards(t *testing.T) {
	var nilRunner *CommandCheckRunner
	if _, err := nilRunner.Run(context.Background(), t.TempDir(), &FileEntry{Path: "a.go"}); err == nil {
		t.Fatal("expected error from nil CommandCheckRunner")
	}

	runner := NewCommandCheckRunner("chk-1", "", nil)
	if _, err := runner.Run(context.Background(), t.TempDir(), nil); err == nil {
		t.Fatal("expected error from nil FileEntry")
	}

	// Nil ctx with empty command must skip cleanly without panicking.
	//nolint:staticcheck // intentionally testing nil context safety guard
	res, err := runner.Run(nil, t.TempDir(), &FileEntry{Path: "a.go"})
	if err != nil {
		t.Fatalf("unexpected error for empty command with nil ctx: %v", err)
	}
	if res.Status != CheckStatusSkipped {
		t.Fatalf("expected CheckStatusSkipped, got %q", res.Status)
	}
}
