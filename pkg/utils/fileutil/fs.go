package fileutil

import (
	"os"
	"path/filepath"
	"time"
)

// Stdlib filesystem types and typical os FS helpers live here so callers import
// fileutil instead of pairing it with os for the same job.
type (
	File     = os.File
	FileInfo = os.FileInfo
	FileMode = os.FileMode
	DirEntry = os.DirEntry
)

const (
	PathSeparator     = os.PathSeparator
	PathListSeparator = os.PathListSeparator

	O_RDONLY = os.O_RDONLY
	O_WRONLY = os.O_WRONLY
	O_RDWR   = os.O_RDWR
	O_APPEND = os.O_APPEND
	O_CREATE = os.O_CREATE
	O_EXCL   = os.O_EXCL
	O_SYNC   = os.O_SYNC
	O_TRUNC  = os.O_TRUNC

	ModeDir        = os.ModeDir
	ModeAppend     = os.ModeAppend
	ModeExclusive  = os.ModeExclusive
	ModeTemporary  = os.ModeTemporary
	ModeSymlink    = os.ModeSymlink
	ModeDevice     = os.ModeDevice
	ModeNamedPipe  = os.ModeNamedPipe
	ModeSocket     = os.ModeSocket
	ModeSetuid     = os.ModeSetuid
	ModeSetgid     = os.ModeSetgid
	ModeCharDevice = os.ModeCharDevice
	ModeSticky     = os.ModeSticky
	ModeIrregular  = os.ModeIrregular
	ModeType       = os.ModeType
	ModePerm       = os.ModePerm
)

var (
	ErrNotExist   = os.ErrNotExist
	ErrExist      = os.ErrExist
	ErrPermission = os.ErrPermission
	DevNull       = os.DevNull
)

func writeOpenFlags() int {
	return O_WRONLY | O_RDWR | O_APPEND | O_CREATE | O_TRUNC | O_EXCL
}

func IsNotExist(err error) bool { return os.IsNotExist(err) }

// IgnoreNotExist returns nil if err indicates the file does not exist, otherwise err.
func IgnoreNotExist(err error) error {
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	return err
}

func IsExist(err error) bool { return os.IsExist(err) }

func IsPermission(err error) bool { return os.IsPermission(err) }

// validateAndGuardMutation validates path safety and enforces test-time repo mutation safety.
func validateAndGuardMutation(path string) error {
	if err := ValidateSafePath(path); err != nil {
		return err
	}
	guardRepoMutation(path)
	return nil
}

func WriteFile(name string, data []byte, perm FileMode) error {
	if name == "" {
		return os.WriteFile("", data, perm)
	}
	name = filepath.Clean(name)
	if err := validateAndGuardMutation(name); err != nil {
		return err
	}
	t0 := nowIfMetricsEnabled()
	err := os.WriteFile(name, data, perm)
	var n int64
	if err == nil {
		n = int64(len(data))
	}
	recordIOOp(OpWrite, name, n, t0, err)
	return err
}

func runGuardedMutationOp(path string, op IOOp, fn func(string) error) error {
	if path == "" {
		return fn("")
	}
	clean := filepath.Clean(path)
	if err := validateAndGuardMutation(clean); err != nil {
		return err
	}
	t0 := nowIfMetricsEnabled()
	err := fn(clean)
	recordIOOp(op, clean, 0, t0, err)
	return err
}

func runSafeReadOp[T any](path string, op IOOp, fn func(string) (T, error), byteCount func(T) int64) (T, error) {
	if path == "" {
		return fn("")
	}
	clean := filepath.Clean(path)
	if err := ValidateSafePath(clean); err != nil {
		var zero T
		return zero, err
	}
	t0 := nowIfMetricsEnabled()
	res, err := fn(clean)
	var n int64
	if err == nil && byteCount != nil {
		n = byteCount(res)
	}
	recordIOOp(op, clean, n, t0, err)
	return res, err
}

func readValidatedOSFile(path string) ([]byte, error) {
	return os.ReadFile(path) //nolint:gosec // G304: path validated by ValidateSafePath in runSafeReadOp
}

func Mkdir(path string, perm FileMode) error {
	return runGuardedMutationOp(path, OpMkdir, func(p string) error {
		return os.Mkdir(p, perm)
	})
}

func MkdirAll(path string, perm FileMode) error {
	if path == "" {
		return os.MkdirAll("", perm)
	}
	path = filepath.Clean(path)
	if err := ValidateSafePath(path); err != nil {
		return err
	}
	// Check the guard before the existing-directory shortcut so a test that
	// targets an existing directory in protected repository state still panics.
	guardRepoMutation(path)
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return nil
	}
	t0 := nowIfMetricsEnabled()
	err = os.MkdirAll(path, perm)
	recordIOOp(OpMkdir, path, 0, t0, err)
	return err
}

func MkdirTemp(dir, pattern string) (string, error) {
	if dir != "" {
		dir = filepath.Clean(dir)
		if err := validateAndGuardMutation(dir); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(dir, pattern)
}

func CreateTemp(dir, pattern string) (*File, error) {
	if dir != "" {
		dir = filepath.Clean(dir)
		if err := validateAndGuardMutation(dir); err != nil {
			return nil, err
		}
	}
	return os.CreateTemp(dir, pattern)
}

func Create(name string) (*File, error) {
	if name == "" {
		return os.Create("")
	}
	name = filepath.Clean(name)
	if err := validateAndGuardMutation(name); err != nil {
		return nil, err
	}
	return os.Create(name) //nolint:gosec // G304: path validated by validateAndGuardMutation immediately above
}

func Chmod(name string, mode FileMode) error {
	if name == "" {
		return os.Chmod("", mode)
	}
	name = filepath.Clean(name)
	if err := validateAndGuardMutation(name); err != nil {
		return err
	}
	return os.Chmod(name, mode)
}

func Chtimes(name string, atime, mtime time.Time) error {
	if name == "" {
		return os.Chtimes("", atime, mtime)
	}
	name = filepath.Clean(name)
	if err := validateAndGuardMutation(name); err != nil {
		return err
	}
	return os.Chtimes(name, atime, mtime)
}

func Truncate(name string, size int64) error {
	if name == "" {
		return os.Truncate("", size)
	}
	name = filepath.Clean(name)
	if err := validateAndGuardMutation(name); err != nil {
		return err
	}
	return os.Truncate(name, size)
}

func Link(oldname, newname string) error {
	if oldname == "" || newname == "" {
		return os.Link(oldname, newname)
	}
	oldname = filepath.Clean(oldname)
	newname = filepath.Clean(newname)
	if err := ValidateSafePath(oldname); err != nil {
		return err
	}
	if err := validateAndGuardMutation(newname); err != nil {
		return err
	}
	return os.Link(oldname, newname)
}

func Symlink(oldname, newname string) error {
	if newname == "" {
		return os.Symlink(oldname, "")
	}
	newname = filepath.Clean(newname)
	if err := validateAndGuardMutation(newname); err != nil {
		return err
	}
	return os.Symlink(oldname, newname)
}

func Readlink(name string) (string, error) {
	if name == "" {
		return os.Readlink("")
	}
	name = filepath.Clean(name)
	if err := ValidateSafePath(name); err != nil {
		return "", err
	}
	return os.Readlink(name)
}

func Open(name string) (*File, error) {
	if name == "" {
		return os.Open("")
	}
	name = filepath.Clean(name)
	if err := ValidateSafePath(name); err != nil {
		return nil, err
	}
	return os.Open(name) //nolint:gosec // G304: path validated by ValidateSafePath immediately above
}

func OpenFile(name string, flag int, perm FileMode) (*File, error) {
	if name == "" {
		return os.OpenFile("", flag, perm)
	}
	name = filepath.Clean(name)
	if err := ValidateSafePath(name); err != nil {
		return nil, err
	}
	if flag&writeOpenFlags() != 0 {
		guardRepoMutation(name)
	}
	return os.OpenFile(name, flag, perm) //nolint:gosec // G304: path validated by ValidateSafePath immediately above
}

func Remove(path string) error {
	return runGuardedMutationOp(path, OpRemove, os.Remove)
}

func RemoveAll(path string) error {
	return runGuardedMutationOp(path, OpRemove, os.RemoveAll)
}

func RemoveFileIfExists(path string) error {
	err := Remove(path)
	if err != nil && !IsNotExist(err) {
		return err
	}
	return nil
}

func Rename(oldPath, newPath string) error {
	if oldPath == "" || newPath == "" {
		return os.Rename(oldPath, newPath)
	}
	oldPath = filepath.Clean(oldPath)
	newPath = filepath.Clean(newPath)
	if err := validateAndGuardMutation(oldPath); err != nil {
		return err
	}
	if err := validateAndGuardMutation(newPath); err != nil {
		return err
	}
	t0 := nowIfMetricsEnabled()
	err := os.Rename(oldPath, newPath)
	recordIOOp(OpRename, newPath, 0, t0, err)
	return err
}

func Lstat(path string) (FileInfo, error) {
	return runSafeReadOp(path, OpStat, os.Lstat, nil)
}

func Stat(path string) (FileInfo, error) {
	return runSafeReadOp(path, OpStat, os.Stat, nil)
}

// SameFile reports whether fi1 and fi2 describe the same file.
func SameFile(fi1, fi2 FileInfo) bool {
	return os.SameFile(fi1, fi2)
}

// SameInode reports whether path currently resolves to the same underlying file as f.
func SameInode(path string, f *File) bool {
	if f == nil || path == "" {
		return false
	}
	pathInfo, pathErr := Stat(path)
	if pathErr != nil {
		return false
	}
	fdInfo, fdErr := f.Stat()
	if fdErr != nil {
		return false
	}
	return SameFile(pathInfo, fdInfo)
}

func ReadFile(path string) ([]byte, error) {
	return runSafeReadOp(path, OpRead, readValidatedOSFile, func(data []byte) int64 {
		return int64(len(data))
	})
}

func ReadDir(path string) ([]DirEntry, error) {
	return runSafeReadOp(path, OpReadDir, os.ReadDir, nil)
}

func UserHomeDir() (string, error) {
	return os.UserHomeDir()
}

func UserCacheDir() (string, error) {
	return os.UserCacheDir()
}

func TempDir() string {
	return os.TempDir()
}

func Executable() (string, error) {
	return os.Executable()
}

func SyncDir(path string) error {
	dirFD, err := Open(path)
	if err != nil {
		return err
	}
	syncErr := dirFD.Sync()
	closeErr := dirFD.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
