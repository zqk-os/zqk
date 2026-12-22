// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestVendorPathCatalog_ClassifiesAllVendorsOnDarwinAndLinux(t *testing.T) {
	t.Parallel()

	home := "/Users/tester"
	for _, goos := range []string{"darwin", "linux"} {
		goos := goos
		t.Run(goos, func(t *testing.T) {
			t.Parallel()
			cat := NewVendorPathCatalog(home, goos)
			if cat == nil {
				t.Fatal("expected non-nil catalog")
			}

			for _, vendor := range []Vendor{VendorAntigravity, VendorCursor, VendorClaude} {
				entries := cat.EntriesFor(vendor)
				if len(entries) == 0 {
					t.Fatalf("vendor %s: expected catalog entries", vendor)
				}
				var sawDisposable, sawNever bool
				for _, e := range entries {
					if e.Vendor != vendor {
						t.Fatalf("entry vendor mismatch: got %s want %s", e.Vendor, vendor)
					}
					if e.Path == "" {
						t.Fatalf("vendor %s: empty path entry", vendor)
					}
					if !strings.HasPrefix(e.Path, home) {
						t.Fatalf("vendor %s path %q not under home %q", vendor, e.Path, home)
					}
					switch e.Class {
					case PathClassDisposable:
						sawDisposable = true
					case PathClassNeverUnlink:
						sawNever = true
					case PathClassScrubInPlace:
					default:
						t.Fatalf("vendor %s: unknown class %q", vendor, e.Class)
					}
				}
				if !sawDisposable {
					t.Fatalf("vendor %s: expected at least one disposable path", vendor)
				}
				if !sawNever {
					t.Fatalf("vendor %s: expected at least one never-unlink path", vendor)
				}
			}

			assertClass(t, cat, filepath.Join(home, ".cursor", "mcp.json"), PathClassNeverUnlink)
			assertClass(t, cat, filepath.Join(home, ".cursor", "auth.json"), PathClassNeverUnlink)
			assertClass(t, cat, filepath.Join(home, ".claude", ".credentials.json"), PathClassNeverUnlink)
			assertClass(t, cat, filepath.Join(home, ".claude.json"), PathClassNeverUnlink)
			assertClass(t, cat, filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"), PathClassNeverUnlink)
			assertClass(t, cat, filepath.Join(home, ".gemini", "antigravity-ide", "onboarding.json"), PathClassNeverUnlink)

			assertClass(t, cat, filepath.Join(home, ".cursor", "chats"), PathClassDisposable)
			assertClass(t, cat, filepath.Join(home, ".cursor", "acp-sessions"), PathClassDisposable)
			assertClass(t, cat, filepath.Join(home, ".claude", "file-history"), PathClassDisposable)
			assertClass(t, cat, filepath.Join(home, ".gemini", "antigravity", "conversations"), PathClassDisposable)

			switch goos {
			case "darwin":
				assertClass(t, cat, filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb"), PathClassNeverUnlink)
				assertClass(t, cat, filepath.Join(home, "Library", "Application Support", "Antigravity", "User", "globalStorage", "state.vscdb"), PathClassScrubInPlace)
				assertClass(t, cat, filepath.Join(home, "Library", "Application Support", "Cursor", "User", "workspaceStorage"), PathClassScrubInPlace)
				assertClass(t, cat, filepath.Join(home, "Library", "Logs", "Antigravity", "language_server.log"), PathClassDisposable)
			case "linux":
				assertClass(t, cat, filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb"), PathClassNeverUnlink)
				assertClass(t, cat, filepath.Join(home, ".config", "Antigravity", "User", "globalStorage", "state.vscdb"), PathClassScrubInPlace)
				assertClass(t, cat, filepath.Join(home, ".config", "Cursor", "User", "workspaceStorage"), PathClassScrubInPlace)
				assertClass(t, cat, filepath.Join(home, ".config", "Antigravity", "logs", "language_server.log"), PathClassDisposable)
			}
		})
	}
}

func TestVendorPathCatalog_ClassifyPrefersNeverUnlinkOverDisposableParent(t *testing.T) {
	t.Parallel()

	home := "/home/agent"
	cat := NewVendorPathCatalog(home, "linux")
	assertClass(t, cat, filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"), PathClassNeverUnlink)
	assertClass(t, cat, filepath.Join(home, ".gemini", "antigravity", "conversations", "thread.db"), PathClassDisposable)
}

func TestVendorPathCatalog_UnsupportedGOOS(t *testing.T) {
	t.Parallel()

	cat := NewVendorPathCatalog("/tmp/home", "windows")
	if len(cat.Entries()) != 0 {
		t.Fatalf("expected empty catalog for unsupported GOOS, got %d entries", len(cat.Entries()))
	}

	// Empty / dot home yields empty catalog; nil catalog is safe across all accessors.
	if len(NewVendorPathCatalog("", "darwin").Entries()) != 0 {
		t.Fatal("expected empty catalog for empty home")
	}
	var nilCat *VendorPathCatalog
	if nilCat.Entries() != nil || nilCat.EntriesFor(VendorCursor) != nil {
		t.Fatal("expected nil slices for nil catalog")
	}
	if _, ok := nilCat.Classify("/tmp/x"); ok {
		t.Fatal("expected false Classify on nil catalog")
	}

	// classRank ordering and unknown fallback; pathMatchesEntry default branch.
	if classRank(PathClassNeverUnlink) <= classRank(PathClassScrubInPlace) ||
		classRank(PathClassScrubInPlace) <= classRank(PathClassDisposable) ||
		classRank(PathClassDisposable) <= classRank(PathClass("unknown")) {
		t.Fatal("unexpected classRank ordering")
	}
	if pathMatchesEntry("/a/b", "/a", PathClass("unknown")) {
		t.Fatal("unknown class should not match descendants")
	}

	// Multi-match priority upgrade inside Classify (disposable parent + never-unlink child).
	custom := &VendorPathCatalog{
		home: "/h",
		goos: "linux",
		entries: []PathEntry{
			{Vendor: VendorCursor, Class: PathClassDisposable, Path: "/h/root"},
			{Vendor: VendorCursor, Class: PathClassNeverUnlink, Path: "/h/root/secret.json"},
		},
	}
	assertClass(t, custom, "/h/root/secret.json", PathClassNeverUnlink)
}

func assertClass(t *testing.T, cat *VendorPathCatalog, path string, want PathClass) {
	t.Helper()
	class, ok := cat.Classify(path)
	if !ok {
		t.Fatalf("Classify(%q): not found", path)
	}
	if class != want {
		t.Fatalf("Classify(%q): got %s want %s", path, class, want)
	}
}
