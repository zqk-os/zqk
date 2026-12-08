// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package contractchange

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFingerprintLifecyclePreconditions_RejectsTraversalKinds(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	lcDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	if err := fileutil.MkdirAll(lcDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	// Place a decoy file outside the lifecycles directory to verify traversal cannot read it.
	parentDir := filepath.Dir(lcDir)
	if err := fileutil.WriteFile(filepath.Join(parentDir, "escaped_lifecycle.yaml"), []byte("secret"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	invalidKinds := []string{
		"../escaped",
		"sub/priority_plan",
		`sub\priority_plan`,
		"..",
		".",
		"priority_plan\x00evil",
		"a..b",
	}
	for _, kind := range invalidKinds {
		fp, err := FingerprintLifecyclePreconditions(root, kind)
		if err == nil {
			t.Fatalf("expected error for invalid kind %q, got fp=%q", kind, fp)
		}
		if err := EmitForKind(root, kind, "test"); err == nil {
			t.Fatalf("expected EmitForKind to reject invalid kind %q", kind)
		}
	}

	// Whitespace-only projectRoot or kind must fail.
	if _, err := FingerprintLifecyclePreconditions("   ", "priority_plan"); err == nil {
		t.Fatalf("expected error for blank projectRoot")
	}
	if _, err := FingerprintLifecyclePreconditions(root, "   "); err == nil {
		t.Fatalf("expected error for blank kind")
	}
}
