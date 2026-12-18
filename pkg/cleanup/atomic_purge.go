// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// trashDirPrefix is the same-volume staging directory prefix for atomic purge.
const trashDirPrefix = ".zqk-trash-"

const (
	errDirNotQuiescentFmt    = "directory %s not quiescent (err=%v)"
	errRenameStageCleanupFmt = "cleanup: rename %s: %v (stage cleanup: %v)"
)

// pathQuiescerFn overrides Gate 3 for tests. Production uses WaitPathQuiescent.
var pathQuiescerFn func(ctx context.Context, root string, quiet time.Duration) (bool, error)

// SetPathQuiescer overrides the Gate 3 probe used by AtomicPurgeChildren.
// Pass nil to restore WaitPathQuiescent.
func SetPathQuiescer(fn func(ctx context.Context, root string, quiet time.Duration) (bool, error)) {
	pathQuiescerFn = fn
}

// AtomicPurgeChildren renames disposable directory children onto a same-volume
// staging path, then RemoveAlls the stage. Names in preserve and any
// .zqk-trash-* entry are never unlinked. Spec: docs/specs/vendor-data-purge.md Gate 4A.
//
// When quiet > 0, Gate 3 WaitPathQuiescent must pass before mutation.
func AtomicPurgeChildren(ctx context.Context, dir string, preserve map[string]bool, quiet time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if quiet > 0 {
		probe := pathQuiescerFn
		if probe == nil {
			probe = WaitPathQuiescent
		}
		ok, err := probe(ctx, dir, quiet)
		if err != nil || !ok {
			return errfmt.Errorf(errDirNotQuiescentFmt, dir, err)
		}
	}

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}

	stagingRoot := filepath.Join(dir, fmt.Sprintf("%s%d", trashDirPrefix, time.Now().UnixNano()))
	if err := fileutil.MkdirAll(stagingRoot, paths.DirPerm700); err != nil {
		return err
	}

	for _, e := range entries {
		name := e.Name()
		if preserve[name] || strings.HasPrefix(name, trashDirPrefix) {
			continue
		}
		src := filepath.Join(dir, name)
		dst := filepath.Join(stagingRoot, name)
		if renameErr := fileutil.Rename(src, dst); renameErr != nil {
			if cleanupErr := fileutil.RemoveAll(stagingRoot); cleanupErr != nil {
				return errfmt.Errorf(errRenameStageCleanupFmt, src, renameErr, cleanupErr)
			}
			return renameErr
		}
	}
	return fileutil.RemoveAll(stagingRoot)
}
