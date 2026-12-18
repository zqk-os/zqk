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
						// optional per-vendor; Cursor/Antigravity require it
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

			assertNeverUnlink(t, cat, filepath.Join(home, ".cursor", "mcp.json"))
			assertNeverUnlink(t, cat, filepath.Join(home, ".cursor", "auth.json"))
			assertNeverUnlink(t, cat, filepath.Join(home, ".claude", ".credentials.json"))
			assertNeverUnlink(t, cat, filepath.Join(home, ".claude.json"))
			assertNeverUnlink(t, cat, filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"))
			assertNeverUnlink(t, cat, filepath.Join(home, ".gemini", "antigravity-ide", "onboarding.json"))

			assertDisposable(t, cat, filepath.Join(home, ".cursor", "chats"))
			assertDisposable(t, cat, filepath.Join(home, ".cursor", "acp-sessions"))
			assertDisposable(t, cat, filepath.Join(home, ".claude", "file-history"))
			assertDisposable(t, cat, filepath.Join(home, ".gemini", "antigravity", "conversations"))

			switch goos {
			case "darwin":
				assertNeverUnlink(t, cat, filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb"))
				assertScrubInPlace(t, cat, filepath.Join(home, "Library", "Application Support", "Antigravity", "User", "globalStorage", "state.vscdb"))
				assertScrubInPlace(t, cat, filepath.Join(home, "Library", "Application Support", "Cursor", "User", "workspaceStorage"))
				assertDisposable(t, cat, filepath.Join(home, "Library", "Logs", "Antigravity", "language_server.log"))
			case "linux":
				assertNeverUnlink(t, cat, filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb"))
				assertScrubInPlace(t, cat, filepath.Join(home, ".config", "Antigravity", "User", "globalStorage", "state.vscdb"))
				assertScrubInPlace(t, cat, filepath.Join(home, ".config", "Cursor", "User", "workspaceStorage"))
				assertDisposable(t, cat, filepath.Join(home, ".config", "Antigravity", "logs", "language_server.log"))
			}
		})
	}
}

func TestVendorPathCatalog_ClassifyPrefersNeverUnlinkOverDisposableParent(t *testing.T) {
	t.Parallel()

	home := "/home/agent"
	cat := NewVendorPathCatalog(home, "linux")
	protected := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	assertNeverUnlink(t, cat, protected)

	// Nested disposable conversation under same tree remains disposable.
	assertDisposable(t, cat, filepath.Join(home, ".gemini", "antigravity", "conversations", "thread.db"))
}

func TestVendorPathCatalog_UnsupportedGOOS(t *testing.T) {
	t.Parallel()

	cat := NewVendorPathCatalog("/tmp/home", "windows")
	if len(cat.Entries()) != 0 {
		t.Fatalf("expected empty catalog for unsupported GOOS, got %d entries", len(cat.Entries()))
	}
}

func assertNeverUnlink(t *testing.T, cat *VendorPathCatalog, path string) {
	t.Helper()
	class, ok := cat.Classify(path)
	if !ok {
		t.Fatalf("Classify(%q): not found", path)
	}
	if class != PathClassNeverUnlink {
		t.Fatalf("Classify(%q): got %s want %s", path, class, PathClassNeverUnlink)
	}
}

func assertDisposable(t *testing.T, cat *VendorPathCatalog, path string) {
	t.Helper()
	class, ok := cat.Classify(path)
	if !ok {
		t.Fatalf("Classify(%q): not found", path)
	}
	if class != PathClassDisposable {
		t.Fatalf("Classify(%q): got %s want %s", path, class, PathClassDisposable)
	}
}

func assertScrubInPlace(t *testing.T, cat *VendorPathCatalog, path string) {
	t.Helper()
	class, ok := cat.Classify(path)
	if !ok {
		t.Fatalf("Classify(%q): not found", path)
	}
	if class != PathClassScrubInPlace {
		t.Fatalf("Classify(%q): got %s want %s", path, class, PathClassScrubInPlace)
	}
}
