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

// pathQuiescerFn is the Gate 3 probe (WaitPathQuiescent). The quiescence BLI
// wires the real implementation via SetPathQuiescer. When quiet == 0 the probe
// is skipped (caller already verified quiescence, or unit tests).
var pathQuiescerFn func(ctx context.Context, root string, quiet time.Duration) (bool, error)

// SetPathQuiescer wires the Gate 3 WaitPathQuiescent implementation used when
// AtomicPurgeChildren is invoked with a non-zero quiet window.
func SetPathQuiescer(fn func(ctx context.Context, root string, quiet time.Duration) (bool, error)) {
	pathQuiescerFn = fn
}

// AtomicPurgeChildren renames disposable directory children onto a same-volume
// staging path, then RemoveAlls the stage. Names in preserve and any
// .zqk-trash-* entry are never unlinked. Spec: docs/specs/vendor-data-purge.md Gate 4A.
//
// When quiet > 0, a Gate 3 quiescence probe must be wired via SetPathQuiescer;
// otherwise the call fail-closes without mutating the tree.
func AtomicPurgeChildren(ctx context.Context, dir string, preserve map[string]bool, quiet time.Duration) error {
	if quiet > 0 {
		if pathQuiescerFn == nil {
			return errfmt.Errorf("directory %s not quiescent (err=quiescence probe not wired)", dir)
		}
		ok, err := pathQuiescerFn(ctx, dir, quiet)
		if err != nil || !ok {
			return errfmt.Errorf("directory %s not quiescent (err=%v)", dir, err)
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
			// Best-effort staging; RemoveAll still reclaims whatever moved.
			_ = renameErr
		}
	}
	return fileutil.RemoveAll(stagingRoot)
}
