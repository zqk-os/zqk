package fileutil

import (
	"fmt"
	"path/filepath"
)

type atomicTempFile interface {
	Name() string
	Write(p []byte) (int, error)
	Chmod(mode FileMode) error
	Sync() error
	Close() error
}

// WriteFileAtomic writes data to a unique temporary file in targetPath's directory,
// sets permissions, syncs and closes it, then atomically renames it into place.
// On any error, the temporary file is removed via defer so no orphaned .tmp artifacts remain.
func WriteFileAtomic(targetPath string, data []byte, perm FileMode) error {
	return writeFileAtomicWithTemp(targetPath, data, perm, func(dir, pattern string) (atomicTempFile, error) {
		return CreateTemp(dir, pattern)
	})
}

func writeFileAtomicWithTemp(
	targetPath string,
	data []byte,
	perm FileMode,
	createTemp func(dir, pattern string) (atomicTempFile, error),
) error {
	dir := filepath.Dir(targetPath)
	pattern := fmt.Sprintf(".%s.*.tmp", filepath.Base(targetPath))
	f, err := createTemp(dir, pattern)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := f.Name()
	renamed := false
	defer func() {
		if !renamed {
			removeQuietly(tmpPath)
		}
	}()

	if _, err := f.Write(data); err != nil {
		closeQuietly(f)
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Chmod(perm); err != nil {
		closeQuietly(f)
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		closeQuietly(f)
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	renamed = true
	return nil
}
