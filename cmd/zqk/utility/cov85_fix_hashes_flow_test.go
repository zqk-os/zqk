package utility

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cov85BacklogKind = "backlog_item"

// newCov85HashFixCmd roots a fix-hashes command at a bare temp dir; no storage provider is
// opened, so these flows stay in the -short profile.
func newCov85HashFixCmd(t *testing.T) (string, *cobra.Command, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	cmd := NewFixHashesCmd()
	initTestCmdContext(t, cmd, root, nil)
	out := &bytes.Buffer{}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(cmd.Context(), out))
	return root, cmd, out
}

func cov85KindDir(root, kind string) string {
	return filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(kind))
}

func writeCov85File(t *testing.T, path, body string) string {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(body), paths.FilePerm644))
	return path
}

func cov85ContentHash(t *testing.T, path string) string {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func cov85Registry(dir string) *storage.HashRegistry {
	return storage.NewHashRegistry(pkgctx.NewSystemContext(), cov85BacklogKind, dir)
}

func cov85RegisteredHash(t *testing.T, file string) string {
	t.Helper()
	reg := cov85Registry(filepath.Dir(file))
	require.NoError(t, reg.Load())
	return reg.GetHash(filepath.Base(file))
}

func seedCov85Hash(t *testing.T, file, hash string) {
	t.Helper()
	reg := cov85Registry(filepath.Dir(file))
	reg.SetHash(filepath.Base(file), hash)
	require.NoError(t, reg.Save())
}

func TestCov85RunFixHashes_PersistsContentHashPerFile(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	dir := cov85KindDir(root, cov85BacklogKind)
	a := writeCov85File(t, filepath.Join(dir, "BLI-cov85-a.yaml"), "id: BLI-cov85-a\nkind: backlog_item\ntitle: A\n")
	b := writeCov85File(t, filepath.Join(dir, "BLI-cov85-b.yaml"), "id: BLI-cov85-b\nkind: backlog_item\ntitle: B\n")

	require.NoError(t, runFixHashes(cmd, []string{a, b}, false, false, false, "", false, false))
	for _, f := range []string{a, b} {
		assert.Equal(t, cov85ContentHash(t, f), cov85RegisteredHash(t, f), "registry must hold the sha256 of %s", f)
	}
	relA, err := filepath.Rel(root, a)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "Fixed hash for "+relA+" (BLI-cov85-a)")
	assert.Contains(t, out.String(), "Hash fix summary: 2 fixed, 0 skipped, 0 errors (total: 2 objects)")

	out.Reset()
	require.NoError(t, runFixHashes(cmd, []string{a, b}, false, false, true, "", false, false))
	assert.Contains(t, out.String(), "0 fixed, 2 skipped, 0 errors")
	assert.NotContains(t, out.String(), "Fixed hash for")
}

func TestCov85RunFixHashes_DryRunByKindWalksTreeWithoutWriting(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	dir := cov85KindDir(root, cov85BacklogKind)
	writeCov85File(t, filepath.Join(dir, "BLI-cov85-top.yaml"), "id: BLI-cov85-top\nkind: backlog_item\n")
	writeCov85File(t, filepath.Join(dir, "2026-12", "BLI-cov85-nested.yml"), "id: BLI-cov85-nested\nkind: backlog_item\n")
	writeCov85File(t, filepath.Join(dir, ".BLI-cov85-hidden.yaml"), "id: BLI-cov85-hidden\nkind: backlog_item\n")
	writeCov85File(t, filepath.Join(dir, "notes.txt"), "not yaml")

	require.NoError(t, runFixHashes(cmd, nil, false, false, false, cov85BacklogKind, false, true))
	got := out.String()
	assert.Equal(t, 2, strings.Count(got, "Would fix hash for"), got)
	assert.NotContains(t, got, "BLI-cov85-hidden")
	assert.Contains(t, got, "2 would be fixed, 0 skipped, 0 errors (total: 2 objects)")
	assert.Contains(t, got, "Dry run: no changes made.")
	for _, d := range []string{dir, filepath.Join(dir, "2026-12")} {
		_, err := fileutil.Stat(filepath.Join(d, ".backlog_item.hashes"))
		assert.True(t, fileutil.IsNotExist(err), "dry run must not create a registry in %s", d)
	}
}

func TestCov85RunFixHashes_MismatchNeedsForceAndForceRewrites(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	file := writeCov85File(t, filepath.Join(cov85KindDir(root, cov85BacklogKind), "BLI-cov85-m.yaml"), "id: BLI-cov85-m\nkind: backlog_item\ntitle: edited\n")
	stale := strings.Repeat("0", 64)
	seedCov85Hash(t, file, stale)

	err := runFixHashes(cmd, []string{file}, false, false, false, "", false, false)
	require.ErrorContains(t, err, "hash fixing completed with 1 error(s)")
	assert.Contains(t, out.String(), file+": hash mismatch detected (use --force to fix)")
	assert.Equal(t, stale, cov85RegisteredHash(t, file), "a mismatch without --force must leave the registry alone")

	data, err := fileutil.ReadFile(file)
	require.NoError(t, err)
	res := &FixHashesResult{}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	fixed := fixHashForFile(context.Background(), file, data, cov85BacklogKind, "BLI-cov85-m", "BLI-cov85-m.yaml", "", &FixHashesFlags{Force: true}, logger, res)
	assert.True(t, fixed)
	assert.Zero(t, res.ErrorCount, res.Errors)
	assert.Equal(t, cov85ContentHash(t, file), cov85RegisteredHash(t, file))
}

func TestCov85RunFixHashes_SkipsYAMLWithoutIdentity(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	dir := cov85KindDir(root, cov85BacklogKind)
	noID := writeCov85File(t, filepath.Join(dir, "no-id.yaml"), "kind: backlog_item\ntitle: orphan\n")
	noKind := writeCov85File(t, filepath.Join(dir, "no-kind.yaml"), "id: BLI-cov85-nk\ntitle: untyped\n")

	require.NoError(t, runFixHashes(cmd, []string{noID, noKind}, false, false, false, "", false, false))
	assert.Contains(t, out.String(), "0 fixed, 2 skipped, 0 errors (total: 2 objects)")
	_, err := fileutil.Stat(filepath.Join(dir, ".backlog_item.hashes"))
	assert.True(t, fileutil.IsNotExist(err), "skipped files must not create a registry")
}

func TestCov85RunFixHashes_RejectsUnusableInvocations(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	require.ErrorContains(t, runFixHashes(cmd, nil, false, false, false, "goal", true, false), "cannot use --kind and --internal together")
	require.ErrorContains(t, runFixHashes(cmd, nil, false, false, false, "cov85_no_such_kind", false, false), "no YAML files found to process")
	require.ErrorContains(t, runFixHashes(cmd, nil, false, false, false, "goal", false, false), "no YAML files found to process")
	require.ErrorContains(t, runFixHashes(cmd, []string{root}, false, false, false, "", false, false), "no YAML files found to process")
	assert.Empty(t, out.String(), "rejected invocations must not print a summary")
}

func TestCov85ProcessFileForHashFix_ReportsPathAndRegistryFailures(t *testing.T) {
	root, cmd, out := newCov85HashFixCmd(t)
	dir := cov85KindDir(root, cov85BacklogKind)
	file := writeCov85File(t, filepath.Join(dir, "BLI-cov85-r.yaml"), "id: BLI-cov85-r\nkind: backlog_item\n")
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	res := &FixHashesResult{}
	processFileForHashFix(cmd, context.Background(), file, "relative-root", &FixHashesFlags{}, logger, res)
	require.Equal(t, 1, res.ErrorCount)
	assert.Contains(t, res.Errors[0], "failed to get relative path")

	require.NoError(t, fileutil.MkdirAll(filepath.Join(dir, ".backlog_item.hashes"), paths.DirPerm755))
	err := runFixHashes(cmd, []string{file}, false, false, false, "", false, false)
	require.ErrorContains(t, err, "hash fixing completed with 1 error(s)")
	assert.Contains(t, out.String(), file+": failed to load hash registry")
}
