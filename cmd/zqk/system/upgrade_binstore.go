package system

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func syncUpgradeBinaryStore(homeDir, sourceBin string, dryRun bool) *UpgradeBinaryStoreResult {
	exePath := strings.TrimSpace(sourceBin)
	if exePath == emptyValue {
		resolved, err := fileutil.Executable()
		if err != nil {
			fileutil.ObserveSwallowedError(err)
			return &UpgradeBinaryStoreResult{Skipped: true}
		}
		exePath = strings.TrimSpace(resolved)
	}
	if exePath == emptyValue || isTestRunnerBinary(exePath) {
		return &UpgradeBinaryStoreResult{Skipped: true}
	}

	storeDir := paths.UserBinaryStoreDir(homeDir)
	linkPath := paths.UserActiveBinSymlinkPath(homeDir)
	if storeDir == emptyValue || linkPath == emptyValue {
		return &UpgradeBinaryStoreResult{Skipped: true}
	}

	exeName := brand.ExecutableName()
	targetBin := filepath.Join(storeDir, exeName)
	zgrepLink := filepath.Join(storeDir, "zgrep")

	needsBinUpdate, err := binaryNeedsStoreSync(exePath, targetBin)
	if err != nil {
		return &UpgradeBinaryStoreResult{
			StoreDir:    storeDir,
			SymlinkPath: linkPath,
			BinaryPath:  targetBin,
			Warning:     fmt.Sprintf("inspect binary store %s: %v", targetBin, err),
		}
	}
	needsZgrep := symlinkNeedsUpdate(zgrepLink, exeName)
	relTarget := filepath.Join(paths.BinaryStorePlatformTag(), paths.RepoBinDir)
	needsSymlink := symlinkNeedsUpdate(linkPath, relTarget)

	res := &UpgradeBinaryStoreResult{
		StoreDir:       storeDir,
		SymlinkPath:    linkPath,
		BinaryPath:     targetBin,
		Updated:        needsBinUpdate || needsZgrep,
		SymlinkUpdated: needsSymlink,
	}
	if dryRun {
		return res
	}

	_, _, symChanged, symErr := paths.EnsureUserBinaryStoreSymlink(homeDir)
	if symErr != nil {
		res.Warning = symErr.Error()
		res.SymlinkUpdated = false
		return res
	}
	res.SymlinkUpdated = symChanged

	if needsBinUpdate {
		if copyErr := copyExecutableAtomic(exePath, targetBin); copyErr != nil {
			res.Warning = fmt.Sprintf("update binary store %s: %v", targetBin, copyErr)
			res.Updated = false
			return res
		}
	}
	if needsZgrep {
		if zErr := ensureRelativeSymlinkAtomic(zgrepLink, exeName); zErr != nil {
			res.Warning = fmt.Sprintf("update zgrep symlink %s: %v", zgrepLink, zErr)
		}
	}
	return res
}

func isTestRunnerBinary(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasSuffix(base, ".test") ||
		strings.Contains(path, "go-build") ||
		strings.Contains(path, "___go_build")
}

func binaryNeedsStoreSync(srcPath, dstPath string) (bool, error) {
	srcInfo, err := fileutil.Stat(srcPath)
	if err != nil {
		return false, err
	}
	dstInfo, err := fileutil.Stat(dstPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	if os.SameFile(srcInfo, dstInfo) {
		return false, nil
	}
	if srcInfo.Size() != dstInfo.Size() {
		return true, nil
	}
	srcSum, err := fileSHA256(srcPath)
	if err != nil {
		return false, err
	}
	dstSum, err := fileSHA256(dstPath)
	if err != nil {
		fileutil.ObserveSwallowedError(err)
		return true, nil //nolint:nilerr // unreadable destination binary should be replaced
	}
	return !bytes.Equal(srcSum[:], dstSum[:]), nil
}

func fileSHA256(path string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	f, err := fileutil.Open(path)
	if err != nil {
		return zero, err
	}
	defer func() {
		_ = f.Close()
	}()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

func symlinkNeedsUpdate(linkPath, wantTarget string) bool {
	info, err := fileutil.Lstat(linkPath)
	if err != nil || info.Mode()&fileutil.ModeSymlink == 0 {
		return true
	}
	cur, err := fileutil.Readlink(linkPath)
	if err != nil {
		return true
	}
	return cur != wantTarget
}

func copyExecutableAtomic(srcPath, dstPath string) error {
	if err := fileutil.MkdirAll(filepath.Dir(dstPath), paths.DirPerm755); err != nil {
		return err
	}
	src, err := fileutil.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() {
		_ = src.Close()
	}()

	tmpFile, err := os.CreateTemp(filepath.Dir(dstPath), ".zqk-upgrade-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = fileutil.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, src); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(paths.FilePerm755); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := fileutil.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func ensureRelativeSymlinkAtomic(linkPath, target string) error {
	if !symlinkNeedsUpdate(linkPath, target) {
		return nil
	}
	tmpLink := fmt.Sprintf("%s.tmp.%d", linkPath, os.Getpid())
	_ = fileutil.Remove(tmpLink)
	if err := fileutil.Symlink(target, tmpLink); err != nil {
		return err
	}
	if err := fileutil.Rename(tmpLink, linkPath); err != nil {
		_ = fileutil.Remove(tmpLink)
		return err
	}
	return nil
}
