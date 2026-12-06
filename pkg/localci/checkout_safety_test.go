// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package localci

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckout_RejectsLeadingDashSHAAndHandlesNilContext(t *testing.T) {
	t.Run("flag_injection_rejected", func(t *testing.T) {
		called := false
		_, err := Checkout(context.Background(), Options{
			RepoRoot: t.TempDir(),
			SHA:      "--all",
			Git: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				called = true
				return nil, nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
			t.Fatalf("expected leading-dash ref error, got: %v", err)
		}
		if called {
			t.Fatal("git runner must not be invoked when SHA starts with '-'")
		}
	})

	t.Run("nil_context_does_not_panic", func(t *testing.T) {
		//nolint:staticcheck // intentionally testing nil context safety guard
		_, err := Checkout(nil, Options{RepoRoot: ""})
		if err == nil || !strings.Contains(err.Error(), "project root not found") {
			t.Fatalf("expected project root not found error for nil ctx + empty root, got: %v", err)
		}
	})
}

func TestSwingWorkdir_AtomicSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	workdir := filepath.Join(base, "workdir")
	if err := os.Symlink("trees/oldsha", workdir); err != nil {
		t.Fatalf("create initial symlink: %v", err)
	}

	if err := swingWorkdir(base, workdir, "newsha", nil, context.Background(), base); err != nil {
		t.Fatalf("swingWorkdir failed: %v", err)
	}

	got, err := os.Readlink(workdir)
	if err != nil {
		t.Fatalf("readlink workdir: %v", err)
	}
	want := filepath.Join("trees", "newsha")
	if got != want {
		t.Fatalf("expected workdir symlink target %q, got %q", want, got)
	}

	// Ensure no leftover temp symlink remains in base.
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("readdir base: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "workdir.next.") {
			t.Fatalf("unexpected leftover temp symlink: %s", e.Name())
		}
	}
}
