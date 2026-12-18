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

const (
	msgAtomicPurgeFmt         = "AtomicPurgeChildren: %v"
	msgStagingTrashLeftFmt    = "staging trash left behind: %s"
	msgExpectedExistsFmt      = "expected %s to exist: %v"
	msgExpectedRemovedFmt     = "expected %s to be removed"
	msgExpectedNilMissingFmt  = "expected nil for missing dir, got %v"
	msgExpectedQuiescenceFail = "expected quiescence failure"
	payloadKeepCredentials    = "keep-credentials"
	payloadDisposable         = "disposable"
	payloadChat               = "chat"
	payloadKeep               = "keep"
	payloadWipe               = "wipe"
	payloadHot                = "x"
	fileEphemeralSessionDB    = "ephemeral-session.db"
	fileEphemeralLog          = "ephemeral.log"
	fileSessionADB            = "session-a.db"
	fileStoreDB               = "store.db"
	fileKeptTxt               = "kept.txt"
	fileHotBin                = "hot.bin"
	purgeTestSubdirWS1        = "ws1"
	jsonMCPServersEmpty       = `{"mcpServers":{}}`
	jsonTokenX                = `{"token":"x"}`
	jsonEmptyObject           = `{}`
	purgeMissingChildName     = "does-not-exist"
	trashPreexistingSuffix    = "preexisting"
)

func TestAtomicPurgeChildren_PreservesNeverUnlinkAndRemovesDisposable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, pathMCPJSON), []byte(jsonMCPServersEmpty))
	mustWrite(t, filepath.Join(dir, pathAuthJSON), []byte(jsonTokenX))
	mustWrite(t, filepath.Join(dir, pathCLIConfigJSON), []byte(jsonEmptyObject))
	mustWrite(t, filepath.Join(dir, fileSessionADB), []byte(payloadDisposable))
	mustMkdir(t, filepath.Join(dir, subdirChats, purgeTestSubdirWS1))
	mustWrite(t, filepath.Join(dir, subdirChats, purgeTestSubdirWS1, fileStoreDB), []byte(payloadChat))

	preserve := map[string]bool{
		pathMCPJSON:       true,
		pathAuthJSON:      true,
		pathCLIConfigJSON: true,
	}

	mustAtomicPurge(t, dir, preserve)

	assertExists(t, filepath.Join(dir, pathMCPJSON))
	assertExists(t, filepath.Join(dir, pathAuthJSON))
	assertExists(t, filepath.Join(dir, pathCLIConfigJSON))
	assertMissing(t, filepath.Join(dir, fileSessionADB))
	assertMissing(t, filepath.Join(dir, subdirChats))
	assertNoTrashLeft(t, dir)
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
		mustWrite(t, filepath.Join(dir, name), []byte(payloadKeepCredentials))
	}
	mustWrite(t, filepath.Join(dir, fileEphemeralSessionDB), []byte(payloadWipe))
	mustMkdir(t, filepath.Join(dir, subdirChats))

	mustAtomicPurge(t, dir, nil)

	for _, name := range protected {
		assertExists(t, filepath.Join(dir, name))
	}
	assertMissing(t, filepath.Join(dir, fileEphemeralSessionDB))
	assertMissing(t, filepath.Join(dir, subdirChats))
}

func TestAtomicPurgeChildren_SkipsExistingTrashPrefix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	trashName := trashDirPrefix + trashPreexistingSuffix
	mustMkdir(t, filepath.Join(dir, trashName))
	mustWrite(t, filepath.Join(dir, trashName, fileKeptTxt), []byte(payloadKeep))
	mustWrite(t, filepath.Join(dir, fileEphemeralLog), []byte(payloadWipe))

	mustAtomicPurge(t, dir, nil)

	assertExists(t, filepath.Join(dir, trashName, fileKeptTxt))
	assertMissing(t, filepath.Join(dir, fileEphemeralLog))
}

func TestAtomicPurgeChildren_MissingDirIsNoop(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), purgeMissingChildName)
	if err := AtomicPurgeChildren(context.Background(), missing, nil, 0); err != nil {
		t.Fatalf(msgExpectedNilMissingFmt, err)
	}
}

func TestAtomicPurgeChildren_QuiescenceProbeRejectsHotTree(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, fileHotBin), []byte(payloadHot))

	prev := pathQuiescerFn
	t.Cleanup(func() { pathQuiescerFn = prev })
	pathQuiescerFn = func(context.Context, string, time.Duration) (bool, error) {
		return false, nil
	}

	err := AtomicPurgeChildren(context.Background(), dir, nil, time.Second)
	if err == nil {
		t.Fatal(msgExpectedQuiescenceFail)
	}
	assertExists(t, filepath.Join(dir, fileHotBin))
}

func mustAtomicPurge(t *testing.T, dir string, preserve map[string]bool) {
	t.Helper()
	if err := AtomicPurgeChildren(context.Background(), dir, preserve, 0); err != nil {
		t.Fatalf(msgAtomicPurgeFmt, err)
	}
}

func assertNoTrashLeft(t *testing.T, dir string) {
	t.Helper()
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), trashDirPrefix) {
			t.Fatalf(msgStagingTrashLeftFmt, e.Name())
		}
	}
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
		t.Fatalf(msgExpectedExistsFmt, path, err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := fileutil.Stat(path); err == nil {
		t.Fatalf(msgExpectedRemovedFmt, path)
	} else if !fileutil.IsNotExist(err) {
		t.Fatalf("stat %s: %v", path, err)
	}
}
