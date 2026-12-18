// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAtomicPurgeChildren_PreservesNeverUnlinkAndRemovesDisposable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "mcp.json"), []byte(`{"mcpServers":{}}`))
	mustWrite(t, filepath.Join(dir, "auth.json"), []byte(`{"token":"x"}`))
	mustWrite(t, filepath.Join(dir, "cli-config.json"), []byte(`{}`))
	mustWrite(t, filepath.Join(dir, "session-a.db"), []byte("disposable"))
	mustMkdir(t, filepath.Join(dir, "chats", "ws1"))
	mustWrite(t, filepath.Join(dir, "chats", "ws1", "store.db"), []byte("chat"))

	preserve := map[string]bool{
		"mcp.json":        true,
		"auth.json":       true,
		"cli-config.json": true,
	}

	ctx := context.Background()
	if err := AtomicPurgeChildren(ctx, dir, preserve, 0); err != nil {
		t.Fatalf("AtomicPurgeChildren: %v", err)
	}

	assertExists(t, filepath.Join(dir, "mcp.json"))
	assertExists(t, filepath.Join(dir, "auth.json"))
	assertExists(t, filepath.Join(dir, "cli-config.json"))
	assertMissing(t, filepath.Join(dir, "session-a.db"))
	assertMissing(t, filepath.Join(dir, "chats"))

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), trashDirPrefix) {
			t.Fatalf("staging trash left behind: %s", e.Name())
		}
	}
}

// CRIT-1797575417026334000-c2847a1b: credential/MCP never-unlink basenames must
// survive even when the caller omits them from preserve (adversarial / empty map).
func TestAtomicPurgeChildren_CredentialsNeverUnlinkedWithoutPreserve(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	protected := []string{
		pathMCPJSON,
		pathAuthJSON,
		pathCLIConfigJSON,
		pathMCPConfigJSON,
		pathCredentialsJSON,
		pathStateVSCDB,
		relClaudeJSON,
	}
	for _, name := range protected {
		mustWrite(t, filepath.Join(dir, name), []byte("keep-credentials"))
	}
	mustWrite(t, filepath.Join(dir, "ephemeral-session.db"), []byte("wipe"))
	mustMkdir(t, filepath.Join(dir, "chats"))

	// Adversarial: nil preserve — builtin denylist must still protect credentials/MCP.
	if err := AtomicPurgeChildren(context.Background(), dir, nil, 0); err != nil {
		t.Fatalf("AtomicPurgeChildren: %v", err)
	}

	for _, name := range protected {
		assertExists(t, filepath.Join(dir, name))
	}
	assertMissing(t, filepath.Join(dir, "ephemeral-session.db"))
	assertMissing(t, filepath.Join(dir, "chats"))
}

func TestAtomicPurgeChildren_SkipsExistingTrashPrefix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	trashName := trashDirPrefix + "preexisting"
	mustMkdir(t, filepath.Join(dir, trashName))
	mustWrite(t, filepath.Join(dir, trashName, "kept.txt"), []byte("keep"))
	mustWrite(t, filepath.Join(dir, "ephemeral.log"), []byte("wipe"))

	ctx := context.Background()
	if err := AtomicPurgeChildren(ctx, dir, nil, 0); err != nil {
		t.Fatalf("AtomicPurgeChildren: %v", err)
	}

	assertExists(t, filepath.Join(dir, trashName, "kept.txt"))
	assertMissing(t, filepath.Join(dir, "ephemeral.log"))
}

func TestAtomicPurgeChildren_MissingDirIsNoop(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := AtomicPurgeChildren(context.Background(), missing, nil, 0); err != nil {
		t.Fatalf("expected nil for missing dir, got %v", err)
	}
}

func TestAtomicPurgeChildren_QuiescenceProbeRejectsHotTree(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "hot.bin"), []byte("x"))

	prev := pathQuiescerFn
	t.Cleanup(func() { pathQuiescerFn = prev })
	pathQuiescerFn = func(context.Context, string, time.Duration) (bool, error) {
		return false, nil
	}

	err := AtomicPurgeChildren(context.Background(), dir, nil, time.Second)
	if err == nil {
		t.Fatal("expected quiescence failure")
	}
	assertExists(t, filepath.Join(dir, "hot.bin"))
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := fileutil.MkdirAll(path, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
}

func assertExists(t *testing.T, path string) {
	t.Helper()
	if _, err := fileutil.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := fileutil.Stat(path); err == nil {
		t.Fatalf("expected %s to be removed", path)
	} else if !fileutil.IsNotExist(err) {
		t.Fatalf("stat %s: %v", path, err)
	}
}
