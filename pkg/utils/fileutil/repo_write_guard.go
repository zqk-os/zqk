package fileutil

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	defaultProcessDir     = ".zqk/process"
	defaultProjectDataDir = ".zqk"
)

var (
	cachedRepoRoot string
	cachedIsInTest bool
	envOnce        sync.Once
)

func projectDataDirName() string {
	prefix := brand.NamespacePrefix()
	if prefix == "" {
		return defaultProjectDataDir
	}
	return "." + prefix
}

func findWorkspaceRoot(startPath string) string {
	dir, err := filepath.Abs(startPath)
	if err != nil {
		dir = startPath
	}
	pDataDir := projectDataDirName()
	for {
		if _, err := Stat(filepath.Join(dir, pDataDir)); err == nil {
			return dir
		}
		if pDataDir != defaultProjectDataDir {
			if _, err := Stat(filepath.Join(dir, defaultProjectDataDir)); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func fileutilEnv() (repoRoot string, inTest bool) {
	envOnce.Do(func() {
		cachedRepoRoot = findWorkspaceRoot(".")
		cachedIsInTest = zqkenv.IsInTest()
	})
	return cachedRepoRoot, cachedIsInTest
}

// WorkspaceRootForTestIsolation returns the cached checkout root used by the
// repo write guard (empty when not discovered). Safe for test-only skip checks.
func WorkspaceRootForTestIsolation() string {
	root, _ := fileutilEnv()
	return root
}

// guardRepoMutation panics in tests when path would mutate live repo process state.
// Production (non-test) writes are not gated here.
func guardRepoMutation(path string) {
	if path == "" {
		return
	}
	if err := RepoWriteGuardError(path); err != nil {
		// TRACK: [Fatal safety violation]
		panic(err)
	}
}

// RepoWriteGuardError returns a non-nil error when a test write to path would mutate
// protected live checkout state (.zqk). Production (non-test) always returns nil.
func RepoWriteGuardError(path string) error {
	if path == "" {
		return nil
	}
	repo, inTest := fileutilEnv()
	if !inTest {
		return nil
	}
	return ValidateNoRepoStateMutation(path, repo, zqkenv.TestRoot().Get())
}

// IsUnderProtectedRepoRoot reports whether targetPath falls inside protected
// repository state when running under a test context (regardless of ZQK_TEST_ROOT).
func IsUnderProtectedRepoRoot(targetPath string) bool {
	if targetPath == "" {
		return false
	}
	repo, inTest := fileutilEnv()
	if !inTest {
		return false
	}
	return ValidateNoRepoStateMutation(targetPath, repo, "") != nil
}

// ValidateNoRepoStateMutation ensures that targetPath does not write into protected
// repo process state (.zqk/process, .zqk, .zqk-state) when running in a test root context.
func ValidateNoRepoStateMutation(targetPath, repoRoot, testRoot string) error {
	if targetPath == "" || repoRoot == "" {
		return nil
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return errfmt.Errorf("failed to resolve target path: %w", err)
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return errfmt.Errorf("failed to resolve repo root: %w", err)
	}
	absTest := ""
	if testRoot != "" {
		if t, err := filepath.Abs(testRoot); err == nil {
			absTest = t
		}
	}

	if absTest != "" && strings.HasPrefix(absTarget, absTest+string(PathSeparator)) {
		return nil
	}

	pDataDir := projectDataDirName()
	protectedDirs := []string{
		filepath.Join(absRepo, pDataDir, "process"),
		filepath.Join(absRepo, pDataDir),
		filepath.Join(absRepo, pDataDir+"-state"),
		filepath.Join(absRepo, defaultProcessDir),
		filepath.Join(absRepo, defaultProjectDataDir),
		filepath.Join(absRepo, ".zqk-state"),
		filepath.Join(absRepo, "docs", "process"),
	}

	for _, protected := range protectedDirs {
		if absTarget == protected || strings.HasPrefix(absTarget, protected+string(PathSeparator)) {
			return errfmt.Errorf("test isolation violation: write target %s falls inside protected repo state %s", absTarget, protected)
		}
	}

	return nil
}
