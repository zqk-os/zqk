// Package safepath builds filesystem paths confined under a root directory to mitigate
// directory traversal when joining untrusted or external segments (gosec G703).
package safepath

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	emptyValue         = ""
	errEmptyRoot       = "safepath: empty root"
	errPathEscapesRoot = "safepath: path escapes root"
	errNullByte        = "safepath: path contains NUL byte"
	errAbsRootFmt      = "safepath: abs root: %w"
	errRelPathFmt      = "safepath: rel: %w"
	parentDirMarker    = ".."
)

// JoinUnderRoot is filepath.Join(root, elems...) followed by a containment check:
// the result must be lexically under root (after Clean). Rejects empty root, NUL bytes,
// any ".." segment that would escape root, and any symlink (on the target or its
// nearest existing ancestor) that resolves outside root.
func JoinUnderRoot(root string, elems ...string) (string, error) {
	if root == emptyValue {
		return emptyValue, errors.New(errEmptyRoot)
	}
	if strings.ContainsRune(root, 0) {
		return emptyValue, errors.New(errNullByte)
	}
	for _, elem := range elems {
		if strings.ContainsRune(elem, 0) {
			return emptyValue, errors.New(errNullByte)
		}
	}
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		abs, err := filepath.Abs(root)
		if err != nil {
			return emptyValue, errfmt.Errorf(errAbsRootFmt, err)
		}
		root = abs
	}
	parts := append([]string{root}, elems...)
	p := filepath.Join(parts...)
	p = filepath.Clean(p)
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return emptyValue, errfmt.Errorf(errRelPathFmt, err)
	}
	if rel == parentDirMarker || strings.HasPrefix(rel, parentDirMarker+string(fileutil.PathSeparator)) {
		return emptyValue, errors.New(errPathEscapesRoot)
	}

	// F-SEC-006: Verify symlink containment for both existing targets and
	// non-existent leaf paths whose existing ancestor traverses a symlink outside root.
	if err := verifySymlinkContainment(root, p); err != nil {
		return emptyValue, err
	}

	return p, nil
}

func verifySymlinkContainment(root, target string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		// Root itself does not exist yet on disk; lexical containment already succeeded.
		return nil
	}
	cur := target
	for {
		realPath, evalErr := filepath.EvalSymlinks(cur)
		if evalErr == nil {
			realRel, relErr := filepath.Rel(realRoot, realPath)
			if relErr != nil || realRel == parentDirMarker || strings.HasPrefix(realRel, parentDirMarker+string(fileutil.PathSeparator)) {
				return errors.New(errPathEscapesRoot)
			}
			return nil
		}
		if cur == root {
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}
