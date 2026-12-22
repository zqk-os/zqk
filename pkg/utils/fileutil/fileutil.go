package fileutil

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	SecureFilePerm     FileMode = 0o600
	StandardFilePerm   FileMode = 0o644
	ExecutableFilePerm FileMode = 0o755
	StandardDirPerm    FileMode = 0o755

	secureFilePerm     = SecureFilePerm
	standardFilePerm   = StandardFilePerm
	executableFilePerm = ExecutableFilePerm
	standardDirPerm    = StandardDirPerm
)

func writeFileWithMode(path string, data []byte, mode FileMode) error {
	if err := WriteFile(path, data, mode); err != nil {
		return err
	}
	// os.WriteFile applies the process umask only when creating a file and does
	// not repair an existing file's mode. These named helpers promise a mode, so
	// enforce it after every successful write. Tolerate os.ErrNotExist if a concurrent
	// consumer unlinked the file immediately upon write.
	if err := Chmod(path, mode); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// WriteDurableFile writes data to a temporary file, fsyncs it to disk, and atomically renames it to path with mode.
func WriteDurableFile(path string, data []byte, mode FileMode) error {
	dir := filepath.Dir(path)
	if err := MkdirAll(dir, standardDirPerm); err != nil {
		return err
	}
	tmpFile, err := CreateTemp(dir, ".tmp-durable-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer removeQuietly(tmpPath)

	if _, err := tmpFile.Write(data); err != nil {
		closeQuietly(tmpFile)
		return err
	}
	if err := tmpFile.Chmod(mode); err != nil {
		closeQuietly(tmpFile)
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		closeQuietly(tmpFile)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := RenameFile(tmpPath, path); err != nil {
		return err
	}
	return SyncDir(dir)
}

// WriteDurableStandardFile writes data to a file with standard permissions (0644) and synchronous fsync.
func WriteDurableStandardFile(path string, data []byte) error {
	return WriteDurableFile(path, data, standardFilePerm)
}

// WriteDurableSecureFile writes data to a file with secure permissions (0600) and synchronous fsync.
func WriteDurableSecureFile(path string, data []byte) error {
	return WriteDurableFile(path, data, secureFilePerm)
}

// WriteSecureFile writes data to a file with secure permissions (0600).
func WriteSecureFile(path string, data []byte) error {
	return writeFileWithMode(path, data, secureFilePerm)
}

// WriteSecureJSONIndent marshals v as indented JSON, ensures the parent directory exists, and writes it with secure permissions (0600) with a trailing newline.
func WriteSecureJSONIndent(path string, v any) error {
	dir := filepath.Dir(path)
	if err := MkdirAll(dir, standardDirPerm); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return WriteDurableSecureFile(path, b)
}

// WriteStandardFile writes data to a file with standard permissions (0644).
func WriteStandardFile(path string, data []byte) error {
	return writeFileWithMode(path, data, standardFilePerm)
}

// WriteExecutableFile writes data to a file with executable permissions (0755).
func WriteExecutableFile(path string, data []byte) error {
	return writeFileWithMode(path, data, executableFilePerm)
}

// WriteDurableExecutableFile writes data to a file with executable permissions (0755) and synchronous fsync.
func WriteDurableExecutableFile(path string, data []byte) error {
	return WriteDurableFile(path, data, executableFilePerm)
}

// CopyExecutableFile copies source to target and makes the target executable.
func CopyExecutableFile(source, target string) error {
	data, err := ReadFile(source)
	if err != nil {
		return err
	}
	return WriteExecutableFile(target, data)
}

// EnsureExecutable sets standard executable permissions (0755) on path.
func EnsureExecutable(path string) error {
	return Chmod(path, executableFilePerm)
}

// RenameFile renames a file.
func RenameFile(oldPath, newPath string) error {
	return Rename(oldPath, newPath)
}

// RemoveFile removes the named file or empty directory.
func RemoveFile(path string) error {
	return Remove(path)
}

// EnsureDir ensures that a directory exists with standard permissions (0755).
func EnsureDir(path string) error {
	return MkdirAll(path, standardDirPerm)
}

// Exists reports whether path exists (file or directory).
func Exists(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	if err := ValidateSafePath(trimmed); err != nil {
		return false
	}
	t0 := nowIfMetricsEnabled()
	cleanPath := filepath.Clean(trimmed)
	_, err := os.Stat(cleanPath)
	recordIOOp(OpExists, cleanPath, 0, t0, err)
	return err == nil
}

// IsRegularFile reports whether path exists and is a non-directory file.
func IsRegularFile(path string) bool {
	st, err := Stat(path)
	return err == nil && !st.IsDir()
}

// FileSize returns the size of path when it exists.
func FileSize(path string) (int64, bool) {
	st, err := Stat(path)
	if err != nil {
		return 0, false
	}
	return st.Size(), true
}

// OpenRead opens path for reading.
func OpenRead(path string) (*File, error) {
	return Open(path)
}

// OpenSecureTrunc creates or truncates path for writing with secure permissions (0600).
func OpenSecureTrunc(path string) (*File, error) {
	file, err := OpenFile(path, O_CREATE|O_WRONLY|O_TRUNC, secureFilePerm)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(secureFilePerm); err != nil {
		closeQuietly(file)
		return nil, err
	}
	return file, nil
}

// OpenAppend opens path for append/create with standard file permissions (0644).
func OpenAppend(path string) (*File, error) {
	file, err := OpenFile(path, O_CREATE|O_WRONLY|O_APPEND, standardFilePerm)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(standardFilePerm); err != nil {
		closeQuietly(file)
		return nil, err
	}
	return file, nil
}

// IsYAMLPath returns true if the path ends with .yaml or .yml extension.
func IsYAMLPath(path string) bool {
	ext := filepath.Ext(path)
	return ext == ".yaml" || ext == ".yml"
}

func removeQuietly(path string) {
	if err := Remove(path); err != nil {
		// Best effort remove
		observeSwallowedError(err)
	}
}

// AppendJSONLine marshals v as JSON and appends it followed by a newline to path.
// It creates the parent directory if necessary.
func AppendJSONLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := MkdirAll(filepath.Dir(path), standardDirPerm); err != nil {
		return err
	}
	f, err := OpenAppend(path)
	if err != nil {
		return err
	}
	defer closeQuietly(f)
	_, err = f.Write(append(line, '\n'))
	return err
}

func closeQuietly(c io.Closer) {
	if c != nil {
		if err := c.Close(); err != nil {
			// Best effort close
			observeSwallowedError(err)
		}
	}
}

// WithOpenFile opens a file at path, calls fn with the open *os.File, and guarantees the file is closed on return.
func WithOpenFile(path string, fn func(f *os.File) error) error {
	f, err := Open(path)
	if err != nil {
		return err
	}
	defer closeQuietly(f)
	return fn(f)
}

// ReadPIDFile reads a numeric process ID from path. Returns (0, false) if unreadable or non-positive.
func ReadPIDFile(path string) (int, bool) {
	b, err := ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// EnsureSymlink creates or updates a symlink at linkPath targeting targetPath.
// If linkPath already points to targetPath, it returns the resolved path.
// If linkPath is an existing non-symlink, it returns linkPath unmodified.
func EnsureSymlink(linkPath, targetPath string) (string, error) {
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		absTarget = targetPath
	}
	binDir := filepath.Dir(linkPath)
	if err := EnsureDir(binDir); err != nil {
		return "", err
	}

	if fi, err := Lstat(linkPath); err == nil {
		if fi.Mode()&ModeSymlink == 0 {
			return linkPath, nil
		}
		cur, readErr := Readlink(linkPath)
		if readErr == nil {
			curAbs := cur
			if !filepath.IsAbs(curAbs) {
				curAbs = filepath.Join(binDir, cur)
			}
			if resolved, evalErr := filepath.EvalSymlinks(curAbs); evalErr == nil {
				curAbs = resolved
			}
			symTarget := absTarget
			if filepath.Dir(absTarget) == binDir {
				symTarget = filepath.Base(absTarget)
			}
			if curAbs == absTarget || cur == symTarget {
				absLink, err := filepath.Abs(linkPath)
				if err != nil {
					observeSwallowedError(err)
					return linkPath, nil
				}
				return absLink, nil
			}
		}
		if err := Remove(linkPath); err != nil {
			return "", err
		}
	}

	symlinkTarget := absTarget
	if filepath.Dir(absTarget) == binDir {
		symlinkTarget = filepath.Base(absTarget)
	}

	if err := Symlink(symlinkTarget, linkPath); err != nil {
		if hardErr := os.Link(absTarget, linkPath); hardErr == nil {
			absLink, lErr := filepath.Abs(linkPath)
			if lErr != nil {
				observeSwallowedError(lErr)
				return linkPath, nil
			}
			return absLink, nil
		}
		if copyErr := CopyExecutableFile(absTarget, linkPath); copyErr == nil {
			absLink, lErr := filepath.Abs(linkPath)
			if lErr != nil {
				observeSwallowedError(lErr)
				return linkPath, nil
			}
			return absLink, nil
		}
		return "", err
	}
	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		observeSwallowedError(err)
		return linkPath, nil
	}
	return absLink, nil
}

var swallowedErrorObserver atomic.Pointer[func(error)]

// RegisterSwallowedErrorObserver installs the function that records errors which
// callers intentionally do not return. pkg/logging registers LogSwallowedError
// because this package cannot import pkg/logging without an import cycle.
func RegisterSwallowedErrorObserver(observer func(error)) {
	if observer == nil {
		return
	}
	swallowedErrorObserver.Store(&observer)
}

// ObserveSwallowedError records an error that is intentionally not returned.
func ObserveSwallowedError(err error) {
	if err == nil {
		return
	}
	if observer := swallowedErrorObserver.Load(); observer != nil {
		(*observer)(err)
	}
}

func observeSwallowedError(err error) {
	ObserveSwallowedError(err)
}
