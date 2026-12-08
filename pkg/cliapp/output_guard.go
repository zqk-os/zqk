package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// protectedOutputPrefixes lists repository-relative path prefixes that CLI -o/--output
// must never overwrite (matches MCP write-guard posture; fixes #1972).
var protectedOutputPrefixes = []string{
	".git",
	paths.ProcessDir,
	"bin",
	".claude",
	".agents",
	".agent",
}

// ValidateOutputPath validates a CLI -o/--output destination before writing (fixes #1972):
//  1. Resolves symlinks on existing ancestors and rejects leaf symlinks (never writes through symlinks).
//  2. Enforces containment within the active project root.
//  3. Refuses protected repository surfaces (.git/, .zqk/process/, bin/, .claude/, .agents/, .agent/).
//  4. Refuses to overwrite existing directories, non-regular files (FIFOs/sockets/devices),
//     or executable regular files unless force is true.
func ValidateOutputPath(rawPath string, force bool) (string, error) {
	return validateOutputPathForRoot("", rawPath, force)
}

// WriteSafeOutputFile validates rawPath and writes data to it using perm (fixes #1972).
func WriteSafeOutputFile(cmd *cobra.Command, rawPath string, data []byte, perm os.FileMode) error {
	root := ""
	if cmd != nil {
		if ctx := GetContext(cmd); ctx != nil && ctx.Context != nil {
			root = strings.TrimSpace(ctx.ProjectRoot)
		}
	}
	safePath, err := validateOutputPathForRoot(root, rawPath, IsForce(cmd))
	if err != nil {
		return err
	}
	return fileutil.WriteFile(safePath, data, perm)
}

func validateOutputPathForRoot(explicitRoot, rawPath string, force bool) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || trimmed == "-" {
		return trimmed, nil
	}

	root, err := resolveOutputGuardRoot(explicitRoot)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errfmt.Newf("failed to resolve project root %q", root).Wrap(err)
	}
	realRoot = filepath.Clean(realRoot)

	absTarget := filepath.Clean(trimmed)
	if !filepath.IsAbs(absTarget) {
		absTarget = filepath.Join(root, absTarget)
	}

	// Reject any existing leaf symlink immediately (including dangling symlinks)
	// so -o/--output never writes through a symlink.
	if linfo, lerr := os.Lstat(absTarget); lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			return "", errfmt.Errorf("access denied: refusing to write output through symlink %q", rawPath)
		}
	} else if !os.IsNotExist(lerr) {
		return "", errfmt.Newf("failed to inspect output path %q", rawPath).Wrap(lerr)
	}

	resolvedTarget, err := resolveOutputTargetWithAncestors(absTarget)
	if err != nil {
		return "", errfmt.Newf("failed to resolve output path %q", rawPath).Wrap(err)
	}

	if !fileutil.IsPathWithinDir(resolvedTarget, realRoot) {
		return "", errfmt.Errorf("access denied: output path %q escapes project root %q", rawPath, realRoot)
	}

	rel, err := filepath.Rel(realRoot, resolvedTarget)
	if err != nil {
		return "", errfmt.Newf("failed to compute relative output path for %q", rawPath).Wrap(err)
	}
	normRel := strings.ToLower(filepath.ToSlash(filepath.Clean(rel)))
	for _, prefix := range protectedOutputPrefixes {
		if normRel == prefix || strings.HasPrefix(normRel, prefix+"/") {
			return "", errfmt.Errorf("access denied: refusing to write output into protected path %q (%s)", rawPath, prefix)
		}
	}

	if info, serr := os.Lstat(resolvedTarget); serr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errfmt.Errorf("access denied: refusing to write output through symlink %q", rawPath)
		}
		if info.IsDir() {
			return "", errfmt.Errorf("output path %q is a directory", rawPath)
		}
		if !info.Mode().IsRegular() {
			return "", errfmt.Errorf("access denied: refusing to overwrite non-regular file %q", rawPath)
		}
		if info.Mode()&0o111 != 0 && !force {
			return "", errfmt.Errorf("access denied: refusing to overwrite executable file %q without --force", rawPath)
		}
	} else if !os.IsNotExist(serr) {
		return "", errfmt.Newf("failed to inspect output target %q", rawPath).Wrap(serr)
	}

	return resolvedTarget, nil
}

func resolveOutputGuardRoot(explicitRoot string) (string, error) {
	if explicitRoot != "" {
		return filepath.Abs(explicitRoot)
	}
	if root := strings.TrimSpace(ResolveProjectRoot(".")); root != "" {
		return filepath.Abs(root)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", errfmt.Newf("failed to resolve working directory for output path guard").Wrap(err)
	}
	return filepath.Abs(cwd)
}

// resolveOutputTargetWithAncestors resolves symlinks along the deepest existing
// ancestor of absTarget and re-appends any non-existent trailing path components.
func resolveOutputTargetWithAncestors(absTarget string) (string, error) {
	cur := filepath.Clean(absTarget)
	var suffix []string

	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			out := filepath.Clean(resolved)
			for i := len(suffix) - 1; i >= 0; i-- {
				out = filepath.Join(out, suffix[i])
			}
			return filepath.Clean(out), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(absTarget), nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}
