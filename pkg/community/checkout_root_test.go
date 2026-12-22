// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package community

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
)

// communityCheckoutRoot returns the Go module that contains the test sources.
// paths.ResolveProjectRoot maps a linked git worktree to the primary checkout so
// kernel operations stay on the seated kernel. Repository acceptance tests must
// instead inspect the binaries, scripts, and documentation of the checkout under test.
func communityCheckoutRoot(t *testing.T) string {
	t.Helper()
	root, err := paths.ModuleRootFromPath(".")
	if err != nil {
		t.Fatalf("resolve checkout module root: %v", err)
	}
	return root
}

// preserveGoBuildCaches keeps Go's module and build caches at their locations from
// before a test isolates HOME. Otherwise a packaging build downloads modules into
// the isolated home under t.TempDir(), and the read-only module files make TempDir
// cleanup fail with permission denied.
func preserveGoBuildCaches(t *testing.T) {
	t.Helper()
	modCache := os.Getenv("GOMODCACHE")
	if modCache == "" {
		goPath := os.Getenv("GOPATH")
		if goPath == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatalf("resolve home for Go module cache: %v", err)
			}
			goPath = filepath.Join(home, "go")
		}
		goPath = filepath.SplitList(goPath)[0]
		modCache = filepath.Join(goPath, "pkg", "mod")
	}
	buildCache := os.Getenv("GOCACHE")
	if buildCache == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			t.Fatalf("resolve Go build cache: %v", err)
		}
		buildCache = filepath.Join(cacheDir, "go-build")
	}
	if strings.TrimSpace(modCache) != "" {
		t.Setenv("GOMODCACHE", modCache)
	}
	if strings.TrimSpace(buildCache) != "" {
		t.Setenv("GOCACHE", buildCache)
	}
}
