package safepath

import (
	"errors"
	"io"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CopyDir copies a directory tree from src to dst, confining writes under dst and preserving file modes.
func CopyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fileutil.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}

		targetPath, err := JoinUnderRoot(dst, relPath)
		if err != nil {
			return err
		}

		if d.IsDir() {
			return fileutil.EnsureDir(targetPath)
		}

		return copySingleFileWithMode(path, targetPath)
	})
}

func copySingleFileWithMode(srcPath, dstPath string) error {
	srcFile, err := fileutil.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	if err := fileutil.EnsureDir(filepath.Dir(dstPath)); err != nil {
		return err
	}

	dstFile, err := fileutil.Create(dstPath)
	if err != nil {
		return err
	}

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		if closeErr := dstFile.Close(); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}
	if err := dstFile.Close(); err != nil {
		return err
	}

	if fi, statErr := fileutil.Stat(srcPath); statErr == nil {
		if chmodErr := fileutil.Chmod(dstPath, fi.Mode()); chmodErr != nil {
			return chmodErr
		}
	}
	return nil
}
