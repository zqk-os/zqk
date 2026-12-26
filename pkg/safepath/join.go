// Package safepath builds filesystem paths confined under a root directory to mitigate
// directory traversal when joining untrusted or external segments (gosec G703).
package safepath

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	emptyValue         = ""
	errEmptyRoot       = "safepath: empty root"
	errPathEscapesRoot = "safepath: path escapes root"
	errAbsRootFmt      = "safepath: abs root: %w"
	errRelPathFmt      = "safepath: rel: %w"
	parentDirMarker    = ".."
)

var (
	absFn          = filepath.Abs
	relFn          = filepath.Rel
	readlinkFn     = fileutil.Readlink
	evalSymlinksFn = filepath.EvalSymlinks
)

// JoinUnderRoot is filepath.Join(root, elems...) followed by a containment check:
// the result must be lexically under root (after Clean). Rejects empty root or any
// ".." segment that would escape root.
func JoinUnderRoot(root string, elems ...string) (string, error) {
	if root == emptyValue {
		return emptyValue, errors.New(errEmptyRoot)
	}
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		abs, err := absFn(root)
		if err != nil {
			return emptyValue, errfmt.Errorf(errAbsRootFmt, err)
		}
		root = abs
	}
	parts := append([]string{root}, elems...)
	p := filepath.Join(parts...)
	p = filepath.Clean(p)
	rel, err := relFn(root, p)
	if err != nil {
		return emptyValue, errfmt.Errorf(errRelPathFmt, err)
	}
	if rel == parentDirMarker || strings.HasPrefix(rel, parentDirMarker+string(fileutil.PathSeparator)) {
		return emptyValue, errors.New(errPathEscapesRoot)
	}

	// F-SEC-006: Verify symlink containment for existing targets, non-existent targets
	// under symlinked ancestor directories, and dangling symlinks pointing outside root.
	if err := verifySymlinkContainment(root, p); err != nil {
		return emptyValue, err
	}

	return p, nil
}

func isContainedUnder(base, candidate string) bool {
	rel, err := filepath.Rel(base, candidate)
	if err != nil {
		return false
	}
	return rel != parentDirMarker && !strings.HasPrefix(rel, parentDirMarker+string(fileutil.PathSeparator))
}

func verifySymlinkContainment(root, p string) error {
	realRoot, rErr := evalSymlinksFn(root)
	if rErr != nil {
		observeSwallowedError(rErr)
		return nil
	}

	curr := p
	for {
		if realPath, err := evalSymlinksFn(curr); err == nil {
			if !isContainedUnder(realRoot, realPath) {
				return errors.New(errPathEscapesRoot)
			}
			return nil
		}

		if fi, lErr := fileutil.Lstat(curr); lErr == nil && fi.Mode()&os.ModeSymlink != 0 {
			target, rlErr := readlinkFn(curr)
			if rlErr != nil {
				return errors.New(errPathEscapesRoot)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(curr), target)
			}
			target = filepath.Clean(target)
			// Check both lexical target and its deepest existing ancestor against realRoot.
			if !isContainedUnder(root, target) && !isContainedUnder(realRoot, target) {
				return errors.New(errPathEscapesRoot)
			}
		}

		if curr == root {
			return nil
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return nil
		}
		curr = parent
	}
}

// observeSwallowedError records that an error was intentionally not returned.
func observeSwallowedError(err error) {
	fileutil.ObserveSwallowedError(err)
}
