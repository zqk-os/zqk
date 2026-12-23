package fileutil

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ResolveModuleRootWith searches upward from startDir (or the current working
// directory when startDir is blank) for a go.mod file whose first line declares
// modulePath. Callers may supply custom getwdFn/absFn hooks for testing; nil
// hooks default to Getwd and filepath.Abs.
func ResolveModuleRootWith(
	startDir, modulePath string,
	getwdFn func() (string, error),
	absFn func(string) (string, error),
) (string, error) {
	mod := strings.TrimSpace(modulePath)
	if mod == "" {
		return "", fmt.Errorf("resolve module root: module path must not be empty")
	}
	if getwdFn == nil {
		getwdFn = Getwd
	}
	if absFn == nil {
		absFn = filepath.Abs
	}

	dir := strings.TrimSpace(startDir)
	if dir == "" {
		cwd, err := getwdFn()
		if err != nil {
			return "", fmt.Errorf("resolve module root getwd: %w", err)
		}
		dir = cwd
	} else if !filepath.IsAbs(dir) {
		abs, err := absFn(dir)
		if err != nil {
			return "", fmt.Errorf("resolve module root abs %q: %w", startDir, err)
		}
		dir = abs
	}

	wantHeader := "module " + mod
	for dir = filepath.Clean(dir); ; dir = filepath.Dir(dir) {
		if hasModuleHeader(filepath.Join(dir, "go.mod"), wantHeader) {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("module root containing %s not found starting from %s", mod, startDir)
		}
	}
}

func hasModuleHeader(goModPath, wantHeader string) bool {
	data, err := ReadFile(goModPath)
	if err != nil {
		return false
	}
	line := string(data)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	return strings.TrimSpace(line) == wantHeader
}
