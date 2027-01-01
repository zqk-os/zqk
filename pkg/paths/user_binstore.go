package paths

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// knownOSArchPairs lists canonical GOOS-GOARCH directory segment names used under ~/.zqk/<os>-<arch>/bin.
var knownOSArchPairs = map[string]struct{}{
	"darwin-amd64":  {},
	"darwin-arm64":  {},
	"linux-386":     {},
	"linux-amd64":   {},
	"linux-arm":     {},
	"linux-arm64":   {},
	"windows-386":   {},
	"windows-amd64": {},
	"windows-arm64": {},
	"freebsd-amd64": {},
	"freebsd-arm64": {},
	"openbsd-amd64": {},
}

// BinSymlinkProvisionResult summarizes project ./bin/zqk* symlink provisioning and repair.
type BinSymlinkProvisionResult struct {
	HostBinDir  string
	Provisioned []string
	Repaired    []string
	Skipped     []string
}

// HostOSArch returns the canonical "<os>-<arch>" identifier for the running binary.
func HostOSArch() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// UserBinDir returns the canonical user-level bin directory (~/.zqk/bin).
func UserBinDir() (string, error) {
	home, err := fileutil.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == emptyValue {
		if err != nil {
			return emptyValue, err
		}
		return emptyValue, nil
	}
	return filepath.Join(home, ProjectDataDir, RepoBinDir), nil
}

// UserOSArchBinDir returns the OS/arch-scoped user-level bin directory (~/.zqk/<os>-<arch>/bin).
func UserOSArchBinDir(goos, goarch string) (string, error) {
	home, err := fileutil.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == emptyValue {
		if err != nil {
			return emptyValue, err
		}
		return emptyValue, nil
	}
	return filepath.Join(home, ProjectDataDir, goos+"-"+goarch, RepoBinDir), nil
}

// ResolveHostBinDir locates the active user binary store (~/.zqk/bin or ~/.zqk/<os>-<arch>/bin)
// containing the host product CLI binary. Returns ("", false) when neither exists yet.
func ResolveHostBinDir() (string, bool) {
	return resolveHostBinDirForOSArch(runtime.GOOS, runtime.GOARCH)
}

func resolveHostBinDirForOSArch(goos, goarch string) (string, bool) {
	exeName := brand.ExecutableName()

	userBin, err := UserBinDir()
	if err == nil && userBin != emptyValue {
		// If ~/.zqk/bin is a symlink pointing to a different OS/arch, prefer ~/.zqk/<os>-<arch>/bin.
		userBinMismatched := false
		if linkTarget, readErr := fileutil.Readlink(userBin); readErr == nil {
			if hasMismatchedOSArchPath(linkTarget, goos, goarch) {
				userBinMismatched = true
			}
		}
		if !userBinMismatched && existingFile(filepath.Join(userBin, exeName)) {
			return userBin, true
		}
	}

	archBin, archErr := UserOSArchBinDir(goos, goarch)
	if archErr == nil && archBin != emptyValue {
		if existingFile(filepath.Join(archBin, exeName)) {
			return archBin, true
		}
	}

	return emptyValue, false
}

// ProvisionProjectBinSymlinks symlinks project ./bin/<brand> and ./bin/<brand>-* wrappers
// to the canonical user binary store (~/.zqk/bin or ~/.zqk/<os>-<arch>/bin), and repairs
// any broken or OS/arch-mismatched symlinks without clobbering real non-symlink files.
// When ~/.zqk/bin/zqk does not exist yet, it falls back gracefully without error.
func ProvisionProjectBinSymlinks(projectRoot string) (BinSymlinkProvisionResult, error) {
	var res BinSymlinkProvisionResult
	if strings.TrimSpace(projectRoot) == emptyValue {
		return res, nil
	}

	projectBinDir := resolveProjectBinDir(projectRoot)
	hostBinDir, hasHostBin := ResolveHostBinDir()
	if hasHostBin {
		res.HostBinDir = hostBinDir
		if err := fileutil.EnsureDir(projectBinDir); err != nil {
			return res, err
		}

		targets, err := collectHostBinWrappers(hostBinDir)
		if err != nil {
			return res, err
		}

		for _, name := range targets {
			linkPath := filepath.Join(projectBinDir, name)
			targetPath := filepath.Join(hostBinDir, name)

			fi, lstatErr := fileutil.Lstat(linkPath)
			if lstatErr == nil && fi.Mode()&fileutil.ModeSymlink == 0 {
				// Never clobber a real non-symlink binary or script.
				res.Skipped = append(res.Skipped, linkPath)
				continue
			}

			wasSymlink := lstatErr == nil && fi.Mode()&fileutil.ModeSymlink != 0
			if wasSymlink && !symlinkNeedsRepair(linkPath, targetPath, runtime.GOOS, runtime.GOARCH) {
				continue
			}

			if _, err := fileutil.EnsureSymlink(linkPath, targetPath); err != nil {
				return res, err
			}
			if wasSymlink {
				res.Repaired = append(res.Repaired, linkPath)
			} else {
				res.Provisioned = append(res.Provisioned, linkPath)
			}
		}
	}

	repaired, err := repairExistingProjectBinSymlinks(projectBinDir, hostBinDir, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return res, err
	}
	res.Repaired = append(res.Repaired, repaired...)
	return res, nil
}

// RepairProjectBinSymlinksOnStartup checks project ./bin/zqk and ./bin/zqk-* symlinks
// and repairs any broken, stale, or OS/arch-mismatched symlinks to point to the current
// host's ~/.zqk/bin (or ~/.zqk/<os>-<arch>/bin, or running executable fallback).
// Real non-symlink files are never modified.
func RepairProjectBinSymlinksOnStartup(projectRoot string) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil
	}
	projectBinDir := resolveProjectBinDir(projectRoot)
	hostBinDir, _ := ResolveHostBinDir()
	_, err := repairExistingProjectBinSymlinks(projectBinDir, hostBinDir, runtime.GOOS, runtime.GOARCH)
	return err
}

func resolveProjectBinDir(projectRoot string) string {
	binDir := ResolvePathFromCacheOrConstant(projectRoot, PathAliasRepoBin, RepoBinDir)
	if !filepath.IsAbs(binDir) {
		binDir = filepath.Join(projectRoot, binDir)
	}
	return binDir
}

func collectHostBinWrappers(hostBinDir string) ([]string, error) {
	entries, err := fileutil.ReadDir(hostBinDir)
	if err != nil {
		return nil, err
	}
	exeName := brand.ExecutableName()
	prefix := exeName + "-"
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if name != exeName && !strings.HasPrefix(name, prefix) {
			continue
		}
		if existingFile(filepath.Join(hostBinDir, name)) {
			names = append(names, name)
		}
	}
	return names, nil
}

func repairExistingProjectBinSymlinks(projectBinDir, hostBinDir, goos, goarch string) ([]string, error) {
	entries, err := fileutil.ReadDir(projectBinDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	exeName := brand.ExecutableName()
	prefix := exeName + "-"
	var repaired []string

	for _, entry := range entries {
		name := entry.Name()
		if name != exeName && !strings.HasPrefix(name, prefix) {
			continue
		}
		linkPath := filepath.Join(projectBinDir, name)
		fi, lstatErr := fileutil.Lstat(linkPath)
		if lstatErr != nil || fi.Mode()&fileutil.ModeSymlink == 0 {
			continue
		}

		expectedTarget := resolveRepairTarget(projectBinDir, hostBinDir, name, exeName)
		if !symlinkNeedsRepair(linkPath, expectedTarget, goos, goarch) {
			continue
		}
		if expectedTarget == emptyValue {
			continue
		}
		if _, err := fileutil.EnsureSymlink(linkPath, expectedTarget); err != nil {
			return repaired, err
		}
		repaired = append(repaired, linkPath)
	}
	return repaired, nil
}

func resolveRepairTarget(projectBinDir, hostBinDir, name, exeName string) string {
	if hostBinDir != emptyValue {
		candidate := filepath.Join(hostBinDir, name)
		if existingFile(candidate) {
			return candidate
		}
		// If it's a role wrapper symlink and hostBinDir only has the base binary,
		// point to hostBinDir/<exe> (or projectBinDir/<exe> if present).
		if name != exeName {
			if existingFile(filepath.Join(projectBinDir, exeName)) {
				return filepath.Join(projectBinDir, exeName)
			}
			baseCandidate := filepath.Join(hostBinDir, exeName)
			if existingFile(baseCandidate) {
				return baseCandidate
			}
		}
	}

	if name == exeName && !zqkenv.IsInTest() {
		if self, err := fileutil.Executable(); err == nil && strings.TrimSpace(self) != emptyValue && !isUnsafeProductCLI(self) {
			return self
		}
		if p, err := exec.LookPath(exeName); err == nil && strings.TrimSpace(p) != emptyValue {
			return p
		}
	}
	return emptyValue
}

func symlinkNeedsRepair(linkPath, expectedTarget, goos, goarch string) bool {
	// 1. Broken/dangling symlink.
	if _, statErr := fileutil.Stat(linkPath); statErr != nil {
		return true
	}

	rawTarget, readErr := fileutil.Readlink(linkPath)
	if readErr != nil {
		return true
	}

	// 2. Mismatched OS/arch in raw target or resolved symlink chain.
	if hasMismatchedOSArchPath(rawTarget, goos, goarch) {
		return true
	}
	if resolved, evalErr := filepath.EvalSymlinks(linkPath); evalErr == nil {
		if hasMismatchedOSArchPath(resolved, goos, goarch) {
			return true
		}
	}

	// 3. Stale ~/.zqk/ host path pointing to a different home/bin store than expectedTarget.
	if expectedTarget != emptyValue {
		absExpected, err := filepath.Abs(expectedTarget)
		if err != nil {
			absExpected = expectedTarget
		}
		rawAbs := rawTarget
		if !filepath.IsAbs(rawAbs) {
			rawAbs = filepath.Join(filepath.Dir(linkPath), rawTarget)
		}
		rawAbs = filepath.Clean(rawAbs)
		if isUserZQKStorePath(rawAbs) && rawAbs != filepath.Clean(absExpected) {
			return true
		}
	}

	return false
}

func isUserZQKStorePath(p string) bool {
	slash := filepath.ToSlash(p)
	return strings.Contains(slash, "/"+ProjectDataDir+"/"+RepoBinDir+"/") ||
		hasAnyOSArchBinSegment(slash)
}

func hasAnyOSArchBinSegment(slash string) bool {
	parts := strings.Split(slash, "/")
	for i := 0; i < len(parts)-2; i++ {
		if parts[i] == ProjectDataDir && parts[i+2] == RepoBinDir {
			if _, ok := knownOSArchPairs[parts[i+1]]; ok {
				return true
			}
		}
	}
	return false
}

func hasMismatchedOSArchPath(p, currentOS, currentArch string) bool {
	current := currentOS + "-" + currentArch
	parts := strings.Split(filepath.ToSlash(p), "/")
	for _, seg := range parts {
		if _, ok := knownOSArchPairs[seg]; ok && seg != current {
			return true
		}
	}
	return false
}
