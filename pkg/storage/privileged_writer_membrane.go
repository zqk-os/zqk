package storage

import (
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// socketFileExtension is the UNIX-domain-socket file suffix used by helper daemons.
const socketFileExtension = ".sock"

// privilegedWriterSocketBasename is the socket file name (without brand prefix or extension).
const privilegedWriterSocketBasename = "privileged-writer"

// ProjectScopedPrivilegedWriterSocketPath returns the UNIX socket path scoped to a specific projectRoot.
// Privileged writer sockets are located under .zqk/run/ inside the project root,
// falling back to a short user-private runtime path when the canonical path
// exceeds paths.MaxUnixSocketPathBytes.
func ProjectScopedPrivilegedWriterSocketPath(projectRoot string) string {
	name := brand.NamespacePrefix() + "-" + privilegedWriterSocketBasename + socketFileExtension
	if projectRoot == "" {
		projectRoot = paths.ResolveProjectRoot(".")
	}
	canonical := filepath.Join(projectRoot, paths.ProjectDataDir, "run", name)
	return paths.ResolveUnixSocketPath(canonical, projectRoot)
}

// DefaultPrivilegedWriterSocketPath returns the default UNIX socket path.
// If a project root can be resolved, it returns the project-scoped socket path.
// Otherwise, it falls back to a temporary path under runtime temp dir.
func DefaultPrivilegedWriterSocketPath(projectRoots ...string) string {
	if len(projectRoots) > 0 && projectRoots[0] != "" {
		return ProjectScopedPrivilegedWriterSocketPath(projectRoots[0])
	}
	root := paths.ResolveProjectRoot(".")
	if root != "" {
		return ProjectScopedPrivilegedWriterSocketPath(root)
	}
	name := brand.NamespacePrefix() + "-" + privilegedWriterSocketBasename + socketFileExtension
	return filepath.Join(fileutil.TempDir(), name)
}

func isPathWithinDir(cleanPath, baseDir string) bool {
	base := filepath.Clean(baseDir)
	return cleanPath == base || strings.HasPrefix(cleanPath, base+string(filepath.Separator))
}

func isGlobalTempSocket(path string) bool {
	clean := filepath.Clean(path)
	// Project-scoped sockets under .zqk/run or a hashed user-private runtime dir
	// are scoped to a workspace and never global temp sockets.
	if strings.Contains(clean, filepath.Join(paths.ProjectDataDir, "run")) ||
		paths.IsShortRuntimeSocketPath(clean) {
		return false
	}
	return isPathWithinDir(clean, fileutil.TempDir()) ||
		isPathWithinDir(clean, "/tmp") ||
		isPathWithinDir(clean, "/var/tmp") ||
		isPathWithinDir(clean, "/private/tmp")
}

func resolvePrivilegedWriterSocketPath(projectRoots ...string) string {
	if v := strings.TrimSpace(zqkenv.PrivilegedWriterSocket().Get()); v != "" {
		return v
	}
	return DefaultPrivilegedWriterSocketPath(projectRoots...)
}

func privilegedWriterSocketExists(projectRoots ...string) bool {
	path := resolvePrivilegedWriterSocketPath(projectRoots...)
	// Standalone open-core must NEVER connect to a global tmp socket unless explicitly configured via PRIVILEGED_WRITER_SOCKET.
	if strings.TrimSpace(zqkenv.PrivilegedWriterSocket().Get()) == "" {
		if isGlobalTempSocket(path) {
			return false
		}
	}
	info, err := fileutil.Stat(path)
	if err != nil {
		return false
	}
	// If a socket file exists, check whether a daemon process is actually listening.
	// In Mode A / standalone, a dead socket left on disk after daemon termination or crash
	// must not permanently block local operations.
	if info.Mode()&os.ModeSocket != 0 || strings.HasSuffix(path, socketFileExtension) {
		conn, dialErr := net.DialTimeout("unix", path, 50*time.Millisecond) //nolint:gosec // G704: connection targets a local Unix domain socket
		if dialErr != nil {
			// Socket file exists on disk but no daemon is listening.
			// If it's a project-scoped socket and not an explicit env override, clean it up.
			if strings.TrimSpace(zqkenv.PrivilegedWriterSocket().Get()) == "" {
				_ = fileutil.Remove(path)
			}
			return false
		}
		_ = conn.Close()
	}
	return true
}

// PrivilegedWriterSocketReachable reports whether a PrivilegedWriter UNIX socket is
// dialable for this project. Prefers env override / current-brand default (CAS path),
// then any `.zqk/run/*-privileged-writer.sock` (tip brand vs stable daemon coexistence).
func PrivilegedWriterSocketReachable(projectRoots ...string) bool {
	if privilegedWriterSocketExists(projectRoots...) {
		return true
	}
	root := ""
	if len(projectRoots) > 0 {
		root = projectRoots[0]
	}
	if root == "" {
		root = paths.ResolveProjectRoot(".")
	}
	if root == "" {
		return false
	}
	patterns := []string{
		filepath.Join(root, paths.ProjectDataDir, "run", "*-"+privilegedWriterSocketBasename+socketFileExtension),
	}
	if shortDir := paths.ShortRuntimeSocketDir(root); shortDir != "" {
		patterns = append(patterns, filepath.Join(shortDir, "*-"+privilegedWriterSocketBasename+socketFileExtension))
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, p := range matches {
			conn, dialErr := net.DialTimeout("unix", p, 50*time.Millisecond)
			if dialErr != nil {
				continue
			}
			_ = conn.Close()
			return true
		}
	}
	return false
}

// PrivilegedWriterSocketPathForProject returns the resolved PrivilegedWriter socket path
// for doctor/ops surfaces (env override, else project-scoped default for this brand).
func PrivilegedWriterSocketPathForProject(projectRoot string) string {
	return resolvePrivilegedWriterSocketPath(projectRoot)
}

// privilegedWriterLocalWriteAllowed reports whether CAS may write locally when the
// PrivilegedWriter daemon is down. Production stays fail-closed; tests opt in via
// ZQK_TEST_ALLOW_CAS_FALLTHROUGH=1 (see pkg/testing test setup).
// — TestRoot auto-allow is
// belt-and-suspenders with zqkenv.ApplyIsolatedStorageEnv; prefer explicit fallthrough flag.
func privilegedWriterLocalWriteAllowed(projectRoots ...string) bool {
	if zqkenv.PrivilegedWriterDaemonRole() {
		return true
	}
	if zqkenv.TestAllowCASFallthrough().Get() == "0" {
		return false
	}
	if zqkenv.TestRoot().Get() != "" {
		return true
	}
	if zqkenv.TestAllowCASFallthrough().Get() == "1" {
		return true
	}
	for _, pr := range projectRoots {
		if pr != "" && IsTestOrTempProjectRoot(pr) {
			return true
		}
	}
	if zqkenv.IsInTest() {
		return true
	}
	// In Mode B / enforced cellular membrane, missing daemon socket is a failure, not a fallback (F-SEC-002).
	if isCellularMembraneEnforced(projectRoots...) {
		return false
	}
	// Socket-absent default: if PrivilegedWriter socket does not exist, write locally (open-core / standalone).
	if !privilegedWriterSocketExists(projectRoots...) {
		return true
	}
	return false
}

func isCellularMembraneEnforced(projectRoots ...string) bool {
	if zqkenv.CellularMembraneModeB().Get() == "1" || zqkenv.EnforceCellularMembrane().Get() == "1" {
		return true
	}
	for _, pr := range projectRoots {
		if pr == "" {
			continue
		}
		if fileutil.Exists(filepath.Join(pr, paths.ProjectDataDir, "mode_b")) ||
			fileutil.Exists(filepath.Join(pr, paths.ProjectDataDir, "cellular_membrane_lockdown")) {
			return true
		}
	}
	return false
}

func dialPrivilegedWriter(projectRoots ...string) (*IPCWriter, error) {
	path := resolvePrivilegedWriterSocketPath(projectRoots...)
	// Standalone open-core must NEVER connect to a global tmp socket unless explicitly configured via PRIVILEGED_WRITER_SOCKET.
	if strings.TrimSpace(zqkenv.PrivilegedWriterSocket().Get()) == "" {
		if isGlobalTempSocket(path) {
			return nil, errfmt.Errorf("refusing to connect to global tmp socket: %s", path)
		}
	}
	return NewIPCWriter(path, projectRoots...)
}

func errPrivilegedWriterUnavailable(err error) error {
	return errfmt.Newf("membrane is fail-closed: PrivilegedWriter daemon unavailable").Wrap(err)
}

// writeObjectViaPrivilegedWriter writes through the PW membrane (fail-closed on dial failure).
func writeObjectViaPrivilegedWriter(ctx context.Context, id, kind string, data []byte) error {
	w, err := dialPrivilegedWriter()
	if err != nil {
		return errPrivilegedWriterUnavailable(err)
	}
	defer w.Close()
	return w.WriteObject(ctx, id, kind, data, false)
}

func executeThroughMembrane(localFn func() error, daemonFn func(w *IPCWriter) error, projectRoots ...string) error {
	if privilegedWriterLocalWriteAllowed(projectRoots...) {
		return localFn()
	}
	w, err := dialPrivilegedWriter(projectRoots...)
	if err != nil {
		return errPrivilegedWriterUnavailable(err)
	}
	defer w.Close()
	return daemonFn(w)
}

// writeCASThroughMembrane routes CAS/draft writes through PrivilegedWriter in production.
// When test local-write is allowed (ZQK_TEST_ROOT or ZQK_TEST_ALLOW_CAS_FALLTHROUGH=1 or IsTestOrTempProjectRoot),
// always use localFn and skip the daemon — a live LaunchAgent would otherwise write into
// the studio tree while the test asserts paths under an isolated root (ghost draft create).
// TRACK: membrane must not leak test creates into live CAS.
func (f *FileObjectStorage) writeCASThroughMembrane(ctx context.Context, id, kind string, data []byte, isDraft bool, localFn func() error) error {
	if err := caspkg.RefuseCriteriaCASWithoutCategory(kind, isDraft, data); err != nil {
		return err
	}
	if err := caspkg.RefuseCASWithoutDescription(kind, isDraft, data); err != nil {
		return err
	}
	root := ""
	if f != nil {
		root = f.projectRoot
	}
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.WriteObject(ctx, id, kind, data, isDraft)
	}, root)
}

func writeCASThroughMembrane(ctx context.Context, id, kind string, data []byte, isDraft bool, localFn func() error) error {
	if err := caspkg.RefuseCriteriaCASWithoutCategory(kind, isDraft, data); err != nil {
		return err
	}
	if err := caspkg.RefuseCASWithoutDescription(kind, isDraft, data); err != nil {
		return err
	}
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.WriteObject(ctx, id, kind, data, isDraft)
	})
}

// renameCASThroughMembrane is the ID-change counterpart of writeCASThroughMembrane.
func (f *FileObjectStorage) renameCASThroughMembrane(ctx context.Context, id, newID, kind string, localFn func() error) error {
	root := ""
	if f != nil {
		root = f.projectRoot
	}
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.RenameObject(ctx, id, newID, kind)
	}, root)
}

func renameCASThroughMembrane(ctx context.Context, id, newID, kind string, localFn func() error) error {
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.RenameObject(ctx, id, newID, kind)
	})
}

// deleteCASThroughMembrane is the delete counterpart of writeCASThroughMembrane.
func (f *FileObjectStorage) deleteCASThroughMembrane(ctx context.Context, id, kind string, localFn func() error) error {
	root := ""
	if f != nil {
		root = f.projectRoot
	}
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.DeleteObject(ctx, id, kind)
	}, root)
}

func deleteCASThroughMembrane(ctx context.Context, id, kind string, localFn func() error) error {
	return executeThroughMembrane(localFn, func(w *IPCWriter) error {
		return w.DeleteObject(ctx, id, kind)
	})
}
