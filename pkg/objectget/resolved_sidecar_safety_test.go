// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package objectget

import (
	"os"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestResolvedSidecar_RejectsPathTraversalAndUsesOwnerRW(t *testing.T) {
	root := t.TempDir()

	badValues := []string{
		"../escape",
		"a/b",
		`a\b`,
		"..",
		".",
		"bad\x00id",
		" leading-space",
	}

	for _, bad := range badValues {
		if _, err := WriteResolvedSidecar(root, map[string]any{
			objects.FieldKeyID:   bad,
			objects.FieldKeyKind: "goal",
		}, "lazy"); err == nil {
			t.Errorf("expected WriteResolvedSidecar to reject unsafe id %q", bad)
		}
		if _, err := WriteResolvedSidecar(root, map[string]any{
			objects.FieldKeyID:   "GOAL-1",
			objects.FieldKeyKind: bad,
		}, "lazy"); err == nil {
			t.Errorf("expected WriteResolvedSidecar to reject unsafe kind %q", bad)
		}
		if _, err := ReadResolvedSidecar(root, "goal", bad); err == nil {
			t.Errorf("expected ReadResolvedSidecar to reject unsafe id %q", bad)
		}
		if _, err := ReadResolvedSidecar(root, bad, "GOAL-1"); err == nil {
			t.Errorf("expected ReadResolvedSidecar to reject unsafe kind %q", bad)
		}
	}

	if _, err := ReadResolvedSidecar("   ", "goal", "GOAL-1"); err == nil || !strings.Contains(err.Error(), "project root") {
		t.Fatalf("expected project root error, got: %v", err)
	}

	// Valid write + read round-trip with 0600 permissions.
	p, err := WriteResolvedSidecar(root, map[string]any{
		objects.FieldKeyID:   "GOAL-123",
		objects.FieldKeyKind: "goal",
	}, "lazy")
	if err != nil {
		t.Fatalf("WriteResolvedSidecar failed: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat sidecar: %v", err)
	}
	if perm := st.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("expected sidecar perm %o, got %o", paths.FilePerm600, perm)
	}
	sc, err := ReadResolvedSidecar(root, "goal", "GOAL-123")
	if err != nil || sc == nil || sc.ID != "GOAL-123" {
		t.Fatalf("ReadResolvedSidecar failed: sc=%+v err=%v", sc, err)
	}
}
