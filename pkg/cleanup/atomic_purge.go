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
	errProtectedDirPurgeFmt  = "cleanup: refusing to purge never-unlink / protected directory: %s"
	errNilCatalogAtomicPurge = "cleanup: vendor path catalog is nil"
)

// builtinNeverUnlinkBasenames are credential/MCP/OAuth basenames that AtomicPurgeChildren
// must never unlink, even when the caller omits them from preserve.
// Spec / REQ: docs/specs/vendor-data-purge.md — never-unlink credential surfaces.
var builtinNeverUnlinkBasenames = map[string]struct{}{
	pathMCPJSON:         {},
	pathAuthJSON:        {},
	pathCLIConfigJSON:   {},
	pathMCPConfigJSON:   {},
	pathCredentialsJSON: {},
	pathStateVSCDB:      {},
	relClaudeJSON:       {},
}

// IsNeverUnlinkBasename reports whether name is a hard-protected credential/MCP basename.
func IsNeverUnlinkBasename(name string) bool {
	_, ok := builtinNeverUnlinkBasenames[name]
	return ok
}

// pathQuiescerFn overrides Gate 3 for tests. Production uses WaitPathQuiescent.
var pathQuiescerFn func(ctx context.Context, root string, quiet time.Duration) (bool, error)

// SetPathQuiescer overrides the Gate 3 probe used by AtomicPurgeChildren.
// Pass nil to restore WaitPathQuiescent.
func SetPathQuiescer(fn func(ctx context.Context, root string, quiet time.Duration) (bool, error)) {
	pathQuiescerFn = fn
}

// NeverUnlinkChildNames returns basenames of catalog never-unlink entries whose
// parent directory is parentDir. Callers merge this into AtomicPurgeChildren
// preserve maps so MCP/auth/credential files fail closed even when omitted.
func NeverUnlinkChildNames(catalog *VendorPathCatalog, parentDir string) map[string]bool {
	out := make(map[string]bool)
	if catalog == nil {
		return out
	}
	parent := filepath.Clean(parentDir)
	for _, e := range catalog.Entries() {
		if e.Class != PathClassNeverUnlink {
			continue
		}
		if filepath.Dir(e.Path) != parent {
			continue
		}
		out[filepath.Base(e.Path)] = true
	}
	return out
}

// mergePreserveNames unions caller preserve names with catalog-derived names.
func mergePreserveNames(base, extra map[string]bool) map[string]bool {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make(map[string]bool)
	for k, v := range base {
		if v {
			out[k] = true
		}
	}
	for k, v := range extra {
		if v {
			out[k] = true
		}
	}
	return out
}

// AtomicPurgeChildrenFailClosed refuses to mutate never-unlink / scrub-in-place
// directories and always preserves never-unlink child basenames from catalog
// (MCP, auth, credentials) even when the caller passes a nil preserve map.
func AtomicPurgeChildrenFailClosed(ctx context.Context, dir string, catalog *VendorPathCatalog, preserve map[string]bool, quiet time.Duration) error {
	if catalog == nil {
		return errfmt.Errorf("%s", errNilCatalogAtomicPurge)
	}
	cleanDir := filepath.Clean(dir)
	if class, ok := catalog.Classify(cleanDir); ok {
		switch class {
		case PathClassNeverUnlink, PathClassScrubInPlace:
			return errfmt.Errorf(errProtectedDirPurgeFmt, cleanDir)
		}
	}
	merged := mergePreserveNames(preserve, NeverUnlinkChildNames(catalog, cleanDir))
	return AtomicPurgeChildren(ctx, cleanDir, merged, quiet)
}

// AtomicPurgeChildren renames disposable directory children onto a same-volume
// staging path, then RemoveAlls the stage. Names in preserve, builtin
// credential/MCP never-unlink basenames, and any .zqk-trash-* entry are never
// unlinked. Spec: docs/specs/vendor-data-purge.md Gate 4A.
//
// When quiet > 0, Gate 3 WaitPathQuiescent must pass before mutation.
// Prefer AtomicPurgeChildrenFailClosed when a VendorPathCatalog is available so
// never-unlink MCP/auth paths cannot be omitted from preserve.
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
		if preserve[name] || IsNeverUnlinkBasename(name) || strings.HasPrefix(name, trashDirPrefix) {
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
