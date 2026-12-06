// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package agentrules

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestListRuleFiles_SkipsAppleDoubleSidecars(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rulesDir := filepath.Join(root, ".cursor", "rules")
	if err := fileutil.MkdirAll(rulesDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(rulesDir, "alpha.mdc"), []byte("# alpha"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(rulesDir, "._alpha.mdc"), []byte("mac sidecar"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	got, err := ListRuleFiles(root, ".cursor/rules")
	if err != nil {
		t.Fatalf("ListRuleFiles failed: %v", err)
	}
	if len(got) != 1 || got[0] != "alpha.mdc" {
		t.Fatalf("expected [alpha.mdc] without ._ sidecar, got %v", got)
	}
}

func TestLoadManifest_RejectsNegativeVersion(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dest := ManifestPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(dest), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(dest, []byte("version: -1\nrules:\n  - a.mdc\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(root); err == nil {
		t.Fatalf("expected LoadManifest to reject negative version")
	}
}
