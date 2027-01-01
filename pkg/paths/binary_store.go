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
	if info, statErr := fileutil.Lstat(linkPath); statErr == nil {
		if info.Mode()&fileutil.ModeSymlink != 0 {
			if cur, readErr := fileutil.Readlink(linkPath); readErr == nil && cur == relTarget {
				return storeDir, linkPath, false, nil
			}
		} else if info.IsDir() {
			entries, readDirErr := fileutil.ReadDir(linkPath)
			if readDirErr != nil {
				return emptyValue, emptyValue, false, fmt.Errorf("inspect existing directory %s: %w", linkPath, readDirErr)
			}
			if len(entries) > 0 {
				return emptyValue, emptyValue, false, fmt.Errorf("existing %s is a non-empty directory; move or remove it to enable OS/arch binary store symlink", linkPath)
			}
			if remErr := fileutil.Remove(linkPath); remErr != nil {
				return emptyValue, emptyValue, false, fmt.Errorf("remove empty directory %s: %w", linkPath, remErr)
			}
		} else {
			return emptyValue, emptyValue, false, fmt.Errorf("existing %s is not a symlink; remove it to enable OS/arch binary store symlink", linkPath)
		}
	} else if !fileutil.IsNotExist(statErr) {
		return emptyValue, emptyValue, false, fmt.Errorf("stat %s: %w", linkPath, statErr)
	}

	tmpLink := fmt.Sprintf("%s.tmp.%d", linkPath, os.Getpid())
	_ = fileutil.Remove(tmpLink)
	if err := fileutil.Symlink(relTarget, tmpLink); err != nil {
		return emptyValue, emptyValue, false, fmt.Errorf("create temporary symlink %s -> %s: %w", tmpLink, relTarget, err)
	}
	if err := fileutil.Rename(tmpLink, linkPath); err != nil {
		_ = fileutil.Remove(tmpLink)
		return emptyValue, emptyValue, false, fmt.Errorf("activate binary store symlink %s -> %s: %w", linkPath, relTarget, err)
	}
	return storeDir, linkPath, true, nil
}
