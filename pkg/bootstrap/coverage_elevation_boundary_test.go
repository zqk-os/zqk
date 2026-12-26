package bootstrap

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCappedDecompressionReader_ExactAndOverflowBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("exact_limit_reaches_eof", func(t *testing.T) {
		t.Parallel()
		r := newCappedDecompressionReader(bytes.NewReader([]byte("abcd")), 4)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, "abcd", string(got))
	})

	t.Run("exceeds_limit_returns_error", func(t *testing.T) {
		t.Parallel()
		r := newCappedDecompressionReader(bytes.NewReader([]byte("abcde")), 4)
		_, err := io.ReadAll(r)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decompressed archive exceeds")
	})

	t.Run("zero_limit_nonempty_stream_fails_immediately", func(t *testing.T) {
		t.Parallel()
		var buf [8]byte
		n, err := newCappedDecompressionReader(bytes.NewReader([]byte("x")), 0).Read(buf[:])
		assert.Zero(t, n)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decompressed archive exceeds")
	})

	t.Run("zero_limit_empty_stream_returns_eof", func(t *testing.T) {
		t.Parallel()
		r := newCappedDecompressionReader(bytes.NewReader(nil), 0)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestEmbeddedArchiveMissingFS_ErrorBranches(t *testing.T) {
	// Sequential: temporarily swaps package-level archiveFS before parallel tests resume.
	orig := archiveFS
	defer func() { archiveFS = orig }()
	archiveFS = embed.FS{}

	assert.Nil(t, ManifestPaths())

	_, _, err := openEmbeddedBootstrapTar()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read embedded bootstrap archive")

	err = walkEmbeddedBootstrapTar(func(*tar.Header, *tar.Reader) (bool, error) {
		return false, nil
	})
	require.Error(t, err)

	_, err = ReadEmbeddedFile("spec_index.json")
	require.Error(t, err)

	_, err = ReadEmbeddedDir("objects")
	require.Error(t, err)

	err = ExtractTo(t.TempDir(), testLogger(), true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read embedded bootstrap archive")

	_, err = SyncBuiltinSpecs(t.TempDir(), SyncSpecsOptions{DryRun: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read embedded bootstrap archive")
}

func TestWalkAndReadEmbeddedDir_Boundaries(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("stop walk early")
	err := walkEmbeddedBootstrapTar(func(*tar.Header, *tar.Reader) (bool, error) {
		return false, sentinel
	})
	require.ErrorIs(t, err, sentinel)

	// "objects" contains nested subdirectories (e.g. objects/kernel/*.yaml); ReadEmbeddedDir
	// must skip nested entries containing "/" while returning direct children if any.
	entries, err := ReadEmbeddedDir("objects")
	require.NoError(t, err)
	for name := range entries {
		assert.NotContains(t, name, "/")
	}
}

func TestResolveTargetPaths_EscapeBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	internalDir, cliSpecsDir := bootstrapSpecDirs(root)
	scriptsDir := filepath.Join(root, scriptsSubdir)
	cleanupDir := filepath.Join(root, cleanupConfigSubdir)

	_, err := resolveArchiveTargetPath("../../../../outside.yaml", "../../../../outside.yaml", internalDir, cliSpecsDir, scriptsDir, cleanupDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "archive entry path escapes target")

	_, err = resolveSpecSyncTargetPath("../../../../outside.yaml", "../../../../outside.yaml", internalDir, cliSpecsDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "archive entry path escapes target")
}

func TestCopyDirRecursive_NestedErrorPropagates(t *testing.T) {
	t.Parallel()

	src := t.TempDir()
	dst := t.TempDir()

	nestedSrc := filepath.Join(src, "nested")
	require.NoError(t, fileutil.EnsureDir(nestedSrc))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(nestedSrc, "item.yaml"), []byte("k: v\n")))

	// Block nested file copy by pre-creating a directory at the target file path.
	blockingDir := filepath.Join(dst, "nested", "item.yaml")
	require.NoError(t, fileutil.EnsureDir(blockingDir))

	err := copyDirRecursive(src, dst, true, testLogger())
	require.Error(t, err)
}

func TestSyncBuiltinSpecsFromGzipTar_StreamAndHeaderErrors(t *testing.T) {
	t.Parallel()

	t.Run("invalid_gzip_stream", func(t *testing.T) {
		t.Parallel()
		_, err := SyncBuiltinSpecsFromGzipTar([]byte("not-gzip"), t.TempDir(), SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to open gzip stream")
	})

	t.Run("invalid_tar_payload", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, writeErr := zw.Write([]byte("corrupt-tar-stream"))
		require.NoError(t, writeErr)
		require.NoError(t, zw.Close())

		_, err := SyncBuiltinSpecsFromGzipTar(buf.Bytes(), t.TempDir(), SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read bootstrap archive")
	})

	t.Run("path_traversal_rejected", func(t *testing.T) {
		t.Parallel()
		data := buildTestTarGz([]tarEntry{
			{name: "sub/../../escape.yaml", content: []byte("bad: true")},
		})
		_, err := SyncBuiltinSpecsFromGzipTar(data, t.TempDir(), SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid path traversal '..'")
	})

	t.Run("oversized_entry_rejected", func(t *testing.T) {
		t.Parallel()
		data := buildTestTarGz([]tarEntry{
			{name: "oversized.yaml", typeflag: tar.TypeReg, size: maxFileSize + 10},
		})
		_, err := SyncBuiltinSpecsFromGzipTar(data, t.TempDir(), SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid or oversized length")
	})

	t.Run("truncated_entry_body_rejected", func(t *testing.T) {
		t.Parallel()
		data := buildTruncatedTarGz("truncated.yaml", 128, []byte("short"))
		_, err := SyncBuiltinSpecsFromGzipTar(data, t.TempDir(), SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read archive entry")
	})
}

func TestSyncBuiltinSpecsFromGzipTar_FilteringAndCommunityDenylist(t *testing.T) {
	// Sequential: mutates package-visible zqkenv.IsCommunityEdition.
	orig := zqkenv.IsCommunityEdition
	defer func() { zqkenv.IsCommunityEdition = orig }()
	zqkenv.IsCommunityEdition = true

	data := buildTestTarGz([]tarEntry{
		{name: ".", typeflag: tar.TypeReg, content: []byte("ignored-dot")},
		{name: "._sidecar.yaml", typeflag: tar.TypeReg, content: []byte("ignored-appledouble")},
		{name: "cli_specs/paste_cursor.yaml", typeflag: tar.TypeReg, content: []byte("denied: true")},
		{name: "scripts/job.yaml", typeflag: tar.TypeReg, content: []byte("script: true")},
		{name: "cleanup_config/clean.yaml", typeflag: tar.TypeReg, content: []byte("cleanup: true")},
		{name: "cli_specs/allowed.yaml", typeflag: tar.TypeReg, content: []byte("allowed: true\n")},
	})

	root := t.TempDir()
	res, err := SyncBuiltinSpecsFromGzipTar(data, root, SyncSpecsOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.UpdatedCount)
	assert.Equal(t, []string{filepath.ToSlash(filepath.Join(paths.CLICommandSpecsDir, "allowed.yaml"))}, res.Updated)
	assert.False(t, fileutil.Exists(filepath.Join(root, paths.CLICommandSpecsDir, "paste_cursor.yaml")))
	assert.False(t, fileutil.Exists(filepath.Join(root, paths.ProcessInternalDir, "._sidecar.yaml")))
}

func TestSyncBuiltinSpecsFromGzipTar_FilesystemErrorBranches(t *testing.T) {
	t.Parallel()

	t.Run("existing_spec_path_is_directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		dirAtTarget := filepath.Join(root, paths.ProcessInternalDir, "collision.yaml")
		require.NoError(t, fileutil.EnsureDir(dirAtTarget))

		data := buildTestTarGz([]tarEntry{
			{name: "collision.yaml", content: []byte("kind: test\n")},
		})
		_, err := SyncBuiltinSpecsFromGzipTar(data, root, SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read existing spec")
	})

	t.Run("parent_dir_blocked_by_regular_file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProcessInternalDir), []byte("blocker")))

		data := buildTestTarGz([]tarEntry{
			{name: "blocked/spec.yaml", content: []byte("kind: test\n")},
		})
		_, err := SyncBuiltinSpecsFromGzipTar(data, root, SyncSpecsOptions{})
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "failed to create directory for") || strings.Contains(err.Error(), "failed to read existing spec"))
	})

	t.Run("write_spec_fails_through_dangling_missing_dir_symlink", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		targetDir := filepath.Join(root, paths.ProcessInternalDir)
		require.NoError(t, fileutil.EnsureDir(targetDir))
		targetLink := filepath.Join(targetDir, "broken_link.yaml")
		missingTarget := filepath.Join(root, "does-not-exist-dir", "target.yaml")
		require.NoError(t, os.Symlink(missingTarget, targetLink))

		data := buildTestTarGz([]tarEntry{
			{name: "broken_link.yaml", content: []byte("kind: test\n")},
		})
		_, err := SyncBuiltinSpecsFromGzipTar(data, root, SyncSpecsOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to write spec")
	})
}
