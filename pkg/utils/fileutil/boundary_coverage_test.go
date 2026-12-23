package fileutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPathSafetyAndInode_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	realFile := filepath.Join(root, "target.txt")
	require.NoError(t, WriteStandardFile(realFile, []byte("hello")))
	otherFile := filepath.Join(root, "other.txt")
	require.NoError(t, WriteStandardFile(otherFile, []byte("world")))

	linkPath := filepath.Join(root, "link.txt")
	require.NoError(t, Symlink(realFile, linkPath))

	cleaned, resolved, done := ResolveExistingSymlinkPath("")
	assert.Equal(t, ".", cleaned)
	assert.Empty(t, resolved)
	assert.True(t, done)

	cleaned, resolved, done = ResolveExistingSymlinkPath("   .   ")
	assert.Equal(t, ".", cleaned)
	assert.Empty(t, resolved)
	assert.True(t, done)

	_, resolved, done = ResolveExistingSymlinkPath(linkPath)
	assert.True(t, done)
	wantResolved, err := filepath.EvalSymlinks(realFile)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(wantResolved), resolved)

	missingPath := filepath.Join(root, "missing-child.txt")
	cleaned, resolved, done = ResolveExistingSymlinkPath(missingPath)
	assert.False(t, done)
	assert.Empty(t, resolved)
	assert.True(t, filepath.IsAbs(cleaned))

	f, err := Open(realFile)
	require.NoError(t, err)
	assert.True(t, SameInode(realFile, f))
	assert.True(t, SameInode(linkPath, f))
	assert.False(t, SameInode(otherFile, f))
	assert.False(t, SameInode(missingPath, f))
	assert.False(t, SameInode("", f))
	assert.False(t, SameInode(realFile, nil))
	require.NoError(t, f.Close())
	assert.False(t, SameInode(realFile, f))

	cacheDir, err := UserCacheDir()
	require.NoError(t, err)
	assert.NotEmpty(t, cacheDir)

	require.Error(t, SyncDir(filepath.Join(root, "no-such-dir")))
}

func TestRepoWriteGuardAndLinkedWorktree_HermeticBoundaries(t *testing.T) {
	assert.Empty(t, findLinkedWorktreeMainRoot(""))

	// Regular repository with .git directory is not a linked worktree.
	regularRepo := t.TempDir()
	require.NoError(t, MkdirAll(filepath.Join(regularRepo, ".git"), 0o755))
	assert.Empty(t, findLinkedWorktreeMainRoot(regularRepo))

	// Invalid .git file without gitdir: prefix, unreadable .git file, and non-.git target return empty.
	badGitRepo := t.TempDir()
	badGitFile := filepath.Join(badGitRepo, ".git")
	require.NoError(t, WriteStandardFile(badGitFile, []byte("not-a-gitdir\n")))
	assert.Empty(t, findLinkedWorktreeMainRoot(badGitRepo))

	nonDotGitRepo := t.TempDir()
	require.NoError(t, WriteStandardFile(filepath.Join(nonDotGitRepo, ".git"), []byte("gitdir: "+filepath.Join(nonDotGitRepo, "other", "worktrees", "wt")+"\n")))
	assert.Empty(t, findLinkedWorktreeMainRoot(nonDotGitRepo))

	if os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(badGitFile, 0o000))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(badGitFile, 0o644))
		})
		assert.Empty(t, findLinkedWorktreeMainRoot(badGitRepo))
	}

	// Linked worktree with commondir resolves mainRepo when mainRepo has .zqk.
	base := t.TempDir()
	mainRepo := filepath.Join(base, "main-repo")
	worktreeGitDir := filepath.Join(mainRepo, ".git", "worktrees", "wt-a")
	linkedWT := filepath.Join(base, "wt-a")
	require.NoError(t, MkdirAll(worktreeGitDir, 0o755))
	require.NoError(t, MkdirAll(linkedWT, 0o755))
	require.NoError(t, WriteStandardFile(filepath.Join(linkedWT, ".git"), []byte("gitdir: "+worktreeGitDir+"\n")))
	require.NoError(t, WriteStandardFile(filepath.Join(worktreeGitDir, "commondir"), []byte("../..\n")))

	// Without .zqk in mainRepo, findLinkedWorktreeMainRoot returns empty.
	assert.Empty(t, findLinkedWorktreeMainRoot(linkedWT))

	// With .zqk in mainRepo, commondir resolution returns mainRepo.
	require.NoError(t, MkdirAll(filepath.Join(mainRepo, ".zqk"), 0o755))
	assert.Equal(t, mainRepo, findLinkedWorktreeMainRoot(linkedWT))

	// Without commondir, parent-directory fallback resolves mainRepo too.
	require.NoError(t, Remove(filepath.Join(worktreeGitDir, "commondir")))
	assert.Equal(t, mainRepo, findLinkedWorktreeMainRoot(linkedWT))

	// Relative gitdir path in .git file resolves identically.
	relGitDir, err := filepath.Rel(linkedWT, worktreeGitDir)
	require.NoError(t, err)
	require.NoError(t, WriteStandardFile(filepath.Join(linkedWT, ".git"), []byte("gitdir: "+relGitDir+"\n")))
	assert.Equal(t, mainRepo, findLinkedWorktreeMainRoot(linkedWT))

	// findWorkspaceRoot discovers nearest ancestor with .zqk and returns empty at filesystem root.
	nested := filepath.Join(mainRepo, "sub", "deep")
	require.NoError(t, MkdirAll(nested, 0o755))
	assert.Equal(t, mainRepo, findWorkspaceRoot(nested))
	assert.Empty(t, findWorkspaceRoot(string(filepath.Separator)))
	assert.NotEmpty(t, projectDataDirName())

	// Getwd caches current working directory and ResetGetwdCache clears the cache.
	ResetGetwdCache()
	wd1, err := Getwd()
	require.NoError(t, err)
	wd2, err := Getwd()
	require.NoError(t, err)
	assert.Equal(t, wd1, wd2)

	// Public repo-write-guard helpers handle empty, temp, and live checkout paths.
	assert.NotEmpty(t, WorkspaceRootForTestIsolation())
	assert.False(t, IsUnderProtectedRepoRoot(""))
	assert.False(t, IsUnderProtectedRepoRoot(filepath.Join(base, "safe.yaml")))
	assert.NoError(t, RepoWriteGuardError(""))
	assert.NoError(t, RepoWriteGuardError(filepath.Join(base, "safe.yaml")))
	if liveRoot := WorkspaceRootForTestIsolation(); liveRoot != "" {
		assert.True(t, IsUnderProtectedRepoRoot(filepath.Join(liveRoot, ".zqk", "process", "probe.yaml")))
	}
}

func TestAtomicWriteSymlinkAndObserver_NegativeBoundaries(t *testing.T) {
	// Swallowed error observer registration and invocation (non-parallel due to global atomic observer).
	prev := swallowedErrorObserver.Load()
	t.Cleanup(func() {
		swallowedErrorObserver.Store(prev)
	})
	RegisterSwallowedErrorObserver(nil)
	var observed []error
	RegisterSwallowedErrorObserver(func(err error) {
		observed = append(observed, err)
	})
	ObserveSwallowedError(nil)
	assert.Empty(t, observed)
	sentinel := errors.New("intentional swallowed error")
	ObserveSwallowedError(sentinel)
	require.Len(t, observed, 1)
	assert.ErrorIs(t, observed[0], sentinel)
	closeQuietly(nil)

	root := t.TempDir()

	// WriteFileAtomic fails cleanly when directory is missing or target is an existing directory.
	require.Error(t, WriteFileAtomic(filepath.Join(root, "missing-dir", "out.txt"), []byte("x"), 0o600))
	dirAsTarget := filepath.Join(root, "existing-dir")
	require.NoError(t, MkdirAll(dirAsTarget, 0o755))
	require.Error(t, WriteFileAtomic(dirAsTarget, []byte("x"), 0o600))

	// WriteDurableFile fails cleanly when target is an existing directory or parent is a file.
	blockingFile := filepath.Join(root, "blocker")
	require.NoError(t, WriteStandardFile(blockingFile, []byte("file")))
	require.Error(t, WriteDurableFile(filepath.Join(blockingFile, "child.txt"), []byte("x"), 0o644))
	require.Error(t, WriteDurableFile(dirAsTarget, []byte("x"), 0o644))
	require.NoError(t, WriteDurableSecureFile(filepath.Join(root, "durable-secure.txt"), []byte("ok")))

	// OpenSecureTrunc and OpenAppend fail closed on missing parent directory.
	_, err := OpenSecureTrunc(filepath.Join(root, "no-parent", "trunc.log"))
	require.Error(t, err)
	_, err = OpenAppend(filepath.Join(root, "no-parent", "append.log"))
	require.Error(t, err)

	// EnsureSymlink covers same-dir creation, idempotent hit, replacement, and non-symlink preservation.
	binDir := filepath.Join(root, "bin")
	require.NoError(t, MkdirAll(binDir, 0o755))
	targetA := filepath.Join(binDir, "zqk-a")
	targetB := filepath.Join(binDir, "zqk-b")
	require.NoError(t, WriteFile(targetA, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, WriteFile(targetB, []byte("#!/bin/sh\n"), 0o755))

	roleLink := filepath.Join(binDir, "zqk-role")
	gotLink, err := EnsureSymlink(roleLink, targetA)
	require.NoError(t, err)
	assert.Equal(t, roleLink, gotLink)

	// Idempotent second call hits already-pointing branch.
	gotAgain, err := EnsureSymlink(roleLink, targetA)
	require.NoError(t, err)
	assert.Equal(t, roleLink, gotAgain)

	// Updating symlink target removes old symlink and retargets cleanly.
	gotUpdated, err := EnsureSymlink(roleLink, targetB)
	require.NoError(t, err)
	assert.Equal(t, roleLink, gotUpdated)
	dest, err := os.Readlink(roleLink)
	require.NoError(t, err)
	assert.Equal(t, "zqk-b", dest)

	// Existing regular file at linkPath is preserved unmodified.
	regularPath := filepath.Join(binDir, "regular-bin")
	require.NoError(t, WriteFile(regularPath, []byte("real"), 0o755))
	preserved, err := EnsureSymlink(regularPath, targetA)
	require.NoError(t, err)
	assert.Equal(t, regularPath, preserved)
}

func TestPathWithinDirReadOnlyAndScanner_Boundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// IsPathWithinDir negative boundaries (empty inputs and incompatible relative/absolute paths).
	assert.False(t, IsPathWithinDir("", root))
	assert.False(t, IsPathWithinDir(root, ""))
	assert.False(t, IsPathWithinDir("relative/child", root))
	assert.True(t, IsPathWithinDir(root, root))
	assert.False(t, IsPathWithinDir(filepath.Dir(root), root))

	// FindFiles exercises deduplication, missing dir, skipDirs, max depth, unreadable subdirs, and matches.
	deepDir := filepath.Join(root, "a", "b", "c", "d", "e")
	unreadable := filepath.Join(root, "secret")
	require.NoError(t, MkdirAll(deepDir, 0o755))
	require.NoError(t, MkdirAll(filepath.Join(root, ".git"), 0o755))
	require.NoError(t, MkdirAll(unreadable, 0o755))
	require.NoError(t, WriteStandardFile(filepath.Join(root, ".git", "target.json"), []byte("{}")))
	require.NoError(t, WriteStandardFile(filepath.Join(deepDir, "target.json"), []byte("{}")))
	goodMatch := filepath.Join(root, "a", "target.json")
	require.NoError(t, WriteStandardFile(goodMatch, []byte("{}")))
	require.NoError(t, os.Chmod(unreadable, 0o000))
	t.Cleanup(func() {
		assert.NoError(t, os.Chmod(unreadable, 0o755))
	})

	matches := FindFiles([]string{root, root, filepath.Join(root, "missing")}, map[string]string{"target.json": "demo"})
	require.Len(t, matches, 1)
	assert.Equal(t, goodMatch, matches[0].Path)

	// Read-only directory exercises CreateTemp, writeFileWithMode, and EnsureSymlink fail-closed paths.
	roDir := filepath.Join(root, "readonly")
	require.NoError(t, MkdirAll(roDir, 0o755))
	existingLink := filepath.Join(roDir, "retarget-link")
	require.NoError(t, Symlink(filepath.Join(root, "old-target"), existingLink))
	t.Cleanup(func() {
		assert.NoError(t, os.Chmod(roDir, 0o755))
	})
	require.NoError(t, os.Chmod(roDir, 0o555))
	if os.Geteuid() != 0 {
		require.Error(t, WriteFileAtomic(filepath.Join(roDir, "a.txt"), []byte("x"), 0o600))
		require.Error(t, WriteDurableFile(filepath.Join(roDir, "b.txt"), []byte("x"), 0o644))
		require.Error(t, WriteSecureFile(filepath.Join(roDir, "c.txt"), []byte("x")))
		_, err := EnsureSymlink(filepath.Join(roDir, "link"), goodMatch)
		require.Error(t, err)
		_, err = EnsureSymlink(existingLink, goodMatch)
		require.Error(t, err)
	}

	// EnsureSymlink fails closed when parent directory path is blocked by a regular file.
	_, err := EnsureSymlink(filepath.Join(goodMatch, "nested-link"), goodMatch)
	require.Error(t, err)
}

func TestFileutilOpenCloseAndGuardAllowlist_Boundaries(t *testing.T) {
	root := t.TempDir()

	// ValidateNoRepoStateMutation handles empty inputs and testRoot allow-list.
	assert.NoError(t, ValidateNoRepoStateMutation("", root, ""))
	assert.NoError(t, ValidateNoRepoStateMutation(filepath.Join(root, "a"), "", ""))
	assert.NoError(t, ValidateNoRepoStateMutation(filepath.Join(root, ".zqk", "process", "x.yaml"), root, root))

	// RecordIO is a clean no-op when metrics are disabled.
	wasEnabled := IsIOMetricsEnabled()
	SetIOMetricsEnabled(false)
	t.Cleanup(func() {
		SetIOMetricsEnabled(wasEnabled)
	})
	RecordIO(OpRead, filepath.Join(root, "noop.txt"), 10, 0, true)

	// closeQuietly exercises non-nil error path on an already-closed file descriptor.
	sample := filepath.Join(root, "close-twice.txt")
	require.NoError(t, WriteStandardFile(sample, []byte("data")))
	f, err := Open(sample)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	closeQuietly(f)

	// OpenSecureTrunc and OpenAppend succeed on valid paths and preserve content.
	truncPath := filepath.Join(root, "trunc.log")
	tf, err := OpenSecureTrunc(truncPath)
	require.NoError(t, err)
	_, err = tf.WriteString("first")
	require.NoError(t, err)
	require.NoError(t, tf.Close())

	af, err := OpenAppend(truncPath)
	require.NoError(t, err)
	_, err = af.WriteString("-second")
	require.NoError(t, err)
	require.NoError(t, af.Close())
	got, err := ReadFile(truncPath)
	require.NoError(t, err)
	assert.Equal(t, "first-second", string(got))
}
