package releasegate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifyTarContents_RejectsHardlinkEscapeAndBackslashTraversal(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	tarPath := filepath.Join(tmpDir, "hardlink.tar.gz")
	f, err := fileutil.Create(tarPath)
	require.NoError(t, err)
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "zqk",
		Typeflag: tar.TypeLink,
		Linkname: "../../etc/passwd",
		Mode:     0o755,
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())
	require.NoError(t, f.Close())

	err = verifyTarGzContents(tarPath, PayloadVerificationOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "insecure hardlink target")
}

func TestVerifyZipContents_RejectsSymlinkAndBackslashTraversal(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// 1. Backslash traversal in zip entry name.
	zipTraversal := filepath.Join(tmpDir, "traversal.zip")
	f1, err := fileutil.Create(zipTraversal)
	require.NoError(t, err)
	zw1 := zip.NewWriter(f1)
	_, err = zw1.Create(`..\evil\zqk`)
	require.NoError(t, err)
	require.NoError(t, zw1.Close())
	require.NoError(t, f1.Close())

	err = verifyZipContents(zipTraversal, PayloadVerificationOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal")
}
