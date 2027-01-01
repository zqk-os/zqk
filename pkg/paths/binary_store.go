package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// BinaryStorePlatformTag returns the canonical "<os>-<arch>" tag for the
// current runtime (for example, "darwin-arm64", "linux-amd64", "linux-arm64").
func BinaryStorePlatformTag() string {
	return BinaryStorePlatformTagFor(runtime.GOOS, runtime.GOARCH)
}

// BinaryStorePlatformTagFor normalizes an OS/architecture pair into "<os>-<arch>".
// Returns an empty string if either component is empty after trimming.
func BinaryStorePlatformTagFor(goos, goarch string) string {
	osName := strings.ToLower(strings.TrimSpace(goos))
	archName := strings.ToLower(strings.TrimSpace(goarch))
	switch archName {
	case "x86_64":
		archName = "amd64"
	case "aarch64":
		archName = "arm64"
	}
	if osName == emptyValue || archName == emptyValue {
		return emptyValue
	}
	return osName + "-" + archName
}

// UserZQKDir returns the user-home kernel directory (~/.zqk).
// When homeDir is empty, it falls back to os.UserHomeDir().
func UserZQKDir(homeDir string) string {
	home := strings.TrimSpace(homeDir)
	if home == emptyValue {
		resolved, err := fileutil.UserHomeDir()
		if err != nil {
			fileutil.ObserveSwallowedError(err)
			return emptyValue
		}
		home = strings.TrimSpace(resolved)
	}
	if home == emptyValue {
		return emptyValue
	}
	return filepath.Join(filepath.Clean(home), ProjectDataDir)
}

// UserBinaryStoreDir returns the OS/arch-scoped binary store directory
// (~/.zqk/<os>-<arch>/bin) for the current runtime.
func UserBinaryStoreDir(homeDir string) string {
	return UserBinaryStoreDirFor(homeDir, runtime.GOOS, runtime.GOARCH)
}

// UserBinaryStoreDirFor returns the OS/arch-scoped binary store directory
// (~/.zqk/<os>-<arch>/bin) for the given OS and architecture.
func UserBinaryStoreDirFor(homeDir, goos, goarch string) string {
	base := UserZQKDir(homeDir)
	tag := BinaryStorePlatformTagFor(goos, goarch)
	if base == emptyValue || tag == emptyValue {
		return emptyValue
	}
	return filepath.Join(base, tag, RepoBinDir)
}

// UserActiveBinSymlinkPath returns the active user binary symlink path (~/.zqk/bin).
func UserActiveBinSymlinkPath(homeDir string) string {
	base := UserZQKDir(homeDir)
	if base == emptyValue {
		return emptyValue
	}
	return filepath.Join(base, RepoBinDir)
}

// UserBinaryStoreExecutablePath returns the path to a named executable inside
// the OS/arch-scoped binary store (~/.zqk/<os>-<arch>/bin/<name>).
// When name is empty, it defaults to brand.ExecutableName().
func UserBinaryStoreExecutablePath(homeDir, name string) string {
	storeDir := UserBinaryStoreDir(homeDir)
	if storeDir == emptyValue {
		return emptyValue
	}
	exe := strings.TrimSpace(name)
	if exe == emptyValue {
		exe = brand.ExecutableName()
	}
	return filepath.Join(storeDir, exe)
}

// EnsureUserBinaryStoreSymlink creates ~/.zqk/<os>-<arch>/bin if missing and
// atomically maintains the ~/.zqk/bin -> <os>-<arch>/bin symlink.
func EnsureUserBinaryStoreSymlink(homeDir string) (storeDir, linkPath string, changed bool, err error) {
	return EnsureUserBinaryStoreSymlinkFor(homeDir, runtime.GOOS, runtime.GOARCH)
}

// EnsureUserBinaryStoreSymlinkFor creates ~/.zqk/<os>-<arch>/bin if missing and
// atomically maintains the ~/.zqk/bin -> <os>-<arch>/bin symlink for the given
// OS and architecture.
func EnsureUserBinaryStoreSymlinkFor(homeDir, goos, goarch string) (storeDir, linkPath string, changed bool, err error) {
	tag := BinaryStorePlatformTagFor(goos, goarch)
	storeDir = UserBinaryStoreDirFor(homeDir, goos, goarch)
	linkPath = UserActiveBinSymlinkPath(homeDir)
	if tag == emptyValue || storeDir == emptyValue || linkPath == emptyValue {
		return emptyValue, emptyValue, false, fmt.Errorf("cannot resolve user binary store paths (home=%q os=%q arch=%q)", homeDir, goos, goarch)
	}

	if err := fileutil.MkdirAll(storeDir, DirPerm755); err != nil {
		return emptyValue, emptyValue, false, fmt.Errorf("create binary store dir %s: %w", storeDir, err)
	}

	relTarget := filepath.Join(tag, RepoBinDir)
	alreadyReady, err := prepareActiveBinSymlinkTarget(linkPath, relTarget)
	if err != nil {
		return emptyValue, emptyValue, false, err
	}
	if alreadyReady {
		return storeDir, linkPath, false, nil
	}

	tmpLink := fmt.Sprintf("%s.tmp.%d", linkPath, os.Getpid())
	if remErr := fileutil.Remove(tmpLink); remErr != nil && !fileutil.IsNotExist(remErr) {
		return emptyValue, emptyValue, false, fmt.Errorf("remove stale temporary symlink %s: %w", tmpLink, remErr)
	}
	if err := fileutil.Symlink(relTarget, tmpLink); err != nil {
		return emptyValue, emptyValue, false, fmt.Errorf("create temporary symlink %s -> %s: %w", tmpLink, relTarget, err)
	}
	if err := fileutil.Rename(tmpLink, linkPath); err != nil {
		if cleanupErr := fileutil.Remove(tmpLink); cleanupErr != nil && !fileutil.IsNotExist(cleanupErr) {
			return emptyValue, emptyValue, false, fmt.Errorf("activate binary store symlink %s -> %s: %w (cleanup %v)", linkPath, relTarget, err, cleanupErr)
		}
		return emptyValue, emptyValue, false, fmt.Errorf("activate binary store symlink %s -> %s: %w", linkPath, relTarget, err)
	}
	return storeDir, linkPath, true, nil
}

func prepareActiveBinSymlinkTarget(linkPath, relTarget string) (bool, error) {
	info, statErr := fileutil.Lstat(linkPath)
	if statErr != nil {
		if !fileutil.IsNotExist(statErr) {
			return false, fmt.Errorf("stat %s: %w", linkPath, statErr)
		}
		return false, nil
	}
	if info.Mode()&fileutil.ModeSymlink != 0 {
		if cur, readErr := fileutil.Readlink(linkPath); readErr == nil && cur == relTarget {
			return true, nil
		}
		return false, nil
	}
	if !info.IsDir() {
		return false, fmt.Errorf("existing %s is not a symlink; remove it to enable OS/arch binary store symlink", linkPath)
	}
	entries, readDirErr := fileutil.ReadDir(linkPath)
	if readDirErr != nil {
		return false, fmt.Errorf("inspect existing directory %s: %w", linkPath, readDirErr)
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("existing %s is a non-empty directory; move or remove it to enable OS/arch binary store symlink", linkPath)
	}
	if remErr := fileutil.Remove(linkPath); remErr != nil {
		return false, fmt.Errorf("remove empty directory %s: %w", linkPath, remErr)
	}
	return false, nil
}
