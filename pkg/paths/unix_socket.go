package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// MaxUnixSocketPathBytes is the safe maximum byte length for a Unix domain
// socket path before falling back to a short user-private runtime directory.
// macOS limits sockaddr_un.sun_path to 104 bytes (Linux 108); 96 leaves safe
// headroom for the null terminator and platform variance.
const MaxUnixSocketPathBytes = 96

const (
	unixSocketHashHexLen     = 16
	unixSocketFallbackTmpDir = "/tmp"
	unixSocketDirPrefix      = "zqk-"
	// representativeSocketBaseLen reserves space for the longest socket basename
	// (e.g. "zqk-privileged-writer.sock") when evaluating $XDG_RUNTIME_DIR length.
	representativeSocketBaseLen = 32
)

// ResolveUnixSocketPath returns canonicalSockPath unchanged when its byte length
// is within MaxUnixSocketPathBytes. Otherwise it deterministically hashes
// projectRoot (first 16 hex chars of SHA-256) and returns a short user-private
// path under $XDG_RUNTIME_DIR/zqk-<uid>/<hash>/<base> (when set and short
// enough) or /tmp/zqk-<uid>/<hash>/<base>.
//
// Both listeners (net.Listen) and dialers (net.Dial) should pass the same
// canonicalSockPath and projectRoot so they transparently agree on the active
// socket path.
func ResolveUnixSocketPath(canonicalSockPath, projectRoot string) string {
	if canonicalSockPath == "" || len(canonicalSockPath) <= MaxUnixSocketPathBytes {
		return canonicalSockPath
	}

	base := filepath.Base(canonicalSockPath)
	hash := hashSocketProjectRoot(canonicalSockPath, projectRoot)
	dir := shortRuntimeSocketDirForHash(hash, len(base))
	return filepath.Join(dir, base)
}

// ShortRuntimeSocketDir returns the deterministic user-private short runtime
// directory (<runtimeBase>/zqk-<uid>/<hash>) for projectRoot.
func ShortRuntimeSocketDir(projectRoot string) string {
	if projectRoot == "" {
		return ""
	}
	hash := hashSocketProjectRoot("", projectRoot)
	return shortRuntimeSocketDirForHash(hash, representativeSocketBaseLen)
}

// IsShortRuntimeSocketPath reports whether sockPath resides in a hashed
// project-scoped user-private runtime directory (.../zqk-<uid>/<16-hex>/<base>).
func IsShortRuntimeSocketPath(sockPath string) bool {
	if sockPath == "" {
		return false
	}
	clean := filepath.Clean(sockPath)
	hashDir := filepath.Dir(clean)
	hashName := filepath.Base(hashDir)
	if len(hashName) != unixSocketHashHexLen {
		return false
	}
	for i := 0; i < len(hashName); i++ {
		c := hashName[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	userDir := filepath.Base(filepath.Dir(hashDir))
	return strings.HasPrefix(userDir, unixSocketDirPrefix) && len(userDir) > len(unixSocketDirPrefix)
}

// EnsureUnixSocketDir creates the parent directory for sockPath with 0700
// permissions. When sockPath uses a short user-private runtime directory, both
// the zqk-<uid> and <hash> directories are explicitly tightened to 0700.
func EnsureUnixSocketDir(sockPath string) error {
	if strings.TrimSpace(sockPath) == "" {
		return errfmt.Errorf("unix socket path cannot be empty")
	}
	dir := filepath.Dir(sockPath)
	if err := EnsureDir(dir, DirPerm700); err != nil {
		return err
	}
	if IsShortRuntimeSocketPath(sockPath) {
		userDir := filepath.Dir(dir)
		if err := os.Chmod(userDir, DirPerm700); err != nil {
			return err
		}
		if err := os.Chmod(dir, DirPerm700); err != nil {
			return err
		}
	}
	return nil
}

// WrapUnixSocketBindError annotates Unix socket listen/bind errors with
// actionable sun_path length diagnostics when the path exceeds MaxUnixSocketPathBytes.
func WrapUnixSocketBindError(sockPath string, err error) error {
	if err == nil {
		return nil
	}
	if len(sockPath) > MaxUnixSocketPathBytes {
		return errfmt.Newf("bind unix socket %s (length %d exceeds safe sun_path limit %d bytes)", sockPath, len(sockPath), MaxUnixSocketPathBytes).Wrap(err)
	}
	return errfmt.Newf("listen on unix socket %s", sockPath).Wrap(err)
}

func hashSocketProjectRoot(canonicalSockPath, projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		root = filepath.Dir(canonicalSockPath)
	}
	root = filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != "" {
		root = filepath.Clean(resolved)
	}
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:unixSocketHashHexLen]
}

func shortRuntimeSocketDirForHash(hash string, baseLen int) string {
	userDir := unixSocketUserDirName()
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		candidateDir := filepath.Join(xdg, userDir, hash)
		if len(candidateDir)+1+baseLen <= MaxUnixSocketPathBytes {
			return candidateDir
		}
	}
	return filepath.Join(unixSocketFallbackTmpDir, userDir, hash)
}

func unixSocketUserDirName() string {
	if uid := os.Getuid(); uid >= 0 {
		return fmt.Sprintf("%s%d", unixSocketDirPrefix, uid)
	}
	return unixSocketDirPrefix + "user"
}
