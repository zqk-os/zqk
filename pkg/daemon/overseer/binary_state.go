package overseer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// BinaryFingerprint captures identifying metadata for an executable binary so
// the overseer and CLI can detect when a running daemon predates an upgrade.
type BinaryFingerprint struct {
	Path    string `json:"binary_path,omitempty"`
	Version string `json:"binary_version,omitempty"`
	Mtime   int64  `json:"binary_mtime,omitempty"`
	SHA256  string `json:"binary_sha256,omitempty"`
}

var (
	buildVersionMu       sync.RWMutex
	buildVersionOverride string
)

// SetBuildVersion overrides the build version reported in binary fingerprints.
func SetBuildVersion(version string) {
	buildVersionMu.Lock()
	defer buildVersionMu.Unlock()
	buildVersionOverride = strings.TrimSpace(version)
}

// BuildVersion returns the current executable's build version if available.
func BuildVersion() string {
	buildVersionMu.RLock()
	override := buildVersionOverride
	buildVersionMu.RUnlock()
	if override != "" {
		return override
	}
	if info, ok := debug.ReadBuildInfo(); ok && info != nil {
		if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" {
			return v
		}
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && strings.TrimSpace(setting.Value) != "" {
				rev := strings.TrimSpace(setting.Value)
				if len(rev) > 12 {
					rev = rev[:12]
				}
				return rev
			}
		}
	}
	return ""
}

// FingerprintExecutable computes path, mtime, SHA256, and version metadata for exePath.
func FingerprintExecutable(exePath, buildVersion string) BinaryFingerprint {
	fp := BinaryFingerprint{
		Version: strings.TrimSpace(buildVersion),
	}
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return fp
	}

	resolved := filepath.Clean(trimmed)
	if eval, err := filepath.EvalSymlinks(resolved); err == nil && eval != "" {
		resolved = eval
	}
	fp.Path = resolved

	if fi, err := fileutil.Stat(resolved); err == nil && fi != nil {
		fp.Mtime = fi.ModTime().Unix()
	}

	if f, err := fileutil.Open(resolved); err == nil {
		h := sha256.New()
		if _, copyErr := io.Copy(h, f); copyErr == nil {
			fp.SHA256 = hex.EncodeToString(h.Sum(nil))
		}
		_ = f.Close()
	}

	return fp
}

// CurrentBinaryFingerprint returns the BinaryFingerprint for the currently running executable.
func CurrentBinaryFingerprint() BinaryFingerprint {
	exe, err := fileutil.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return BinaryFingerprint{Version: BuildVersion()}
	}
	return FingerprintExecutable(exe, BuildVersion())
}

// IsBinaryStale returns true when a running daemon's recorded binary fingerprint
// or start timestamp indicates it is running on a different/older binary than current.
func IsBinaryStale(recorded BinaryFingerprint, startedAt time.Time, current BinaryFingerprint) bool {
	if recorded.Version != "" && current.Version != "" && recorded.Version != current.Version {
		return true
	}
	if recorded.SHA256 != "" && current.SHA256 != "" && recorded.SHA256 != current.SHA256 {
		return true
	}
	if recorded.Mtime > 0 && current.Mtime > 0 && recorded.Mtime != current.Mtime {
		return true
	}
	if recorded.Mtime == 0 && recorded.SHA256 == "" && recorded.Version == "" &&
		!startedAt.IsZero() && current.Mtime > 0 && current.Mtime > startedAt.Unix() {
		return true
	}
	return false
}

// ReadLockStartedAt reads the started_at timestamp from a project-local singleton
// daemon lock file without acquiring or modifying the lock.
func ReadLockStartedAt(projectRoot, daemonName string) time.Time {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(daemonName) == "" {
		return time.Time{}
	}
	lockPath := singleton.LockFilePath(projectRoot, daemonName)
	f, err := fileutil.Open(lockPath)
	if err != nil {
		return time.Time{}
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "started_at:") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "started_at:"))
			if ts, parseErr := time.Parse(time.RFC3339, raw); parseErr == nil {
				return ts
			}
		}
	}
	return time.Time{}
}

// EnrichDaemonStatus probes project-local singleton locks for unsupervised daemons
// and evaluates binary staleness against current.
func EnrichDaemonStatus(projectRoot string, status *DaemonStatus, current BinaryFingerprint) {
	if status == nil {
		return
	}

	if status.ActualState == ActualStateRunning {
		status.Supervised = true
		recorded := BinaryFingerprint{
			Path:    status.BinaryPath,
			Version: status.BinaryVersion,
			Mtime:   status.BinaryMtime,
			SHA256:  status.BinarySHA256,
		}
		if IsBinaryStale(recorded, status.StartedAt, current) {
			status.StaleBinary = true
			if status.Hint == "" {
				status.Hint = "Running on stale binary; run 'zqk daemon recycle' or 'zqk daemon restart' to upgrade."
			}
		}
		return
	}

	// Not actively supervised by the overseer: check whether a standalone instance
	// holds the project-local singleton lock so status reports reality honestly.
	running, pid, err := singleton.IsDaemonRunning(projectRoot, status.Name)
	if err != nil || !running {
		status.Supervised = false
		return
	}

	status.ActualState = FormatUnsupervisedState(pid)
	status.PID = pid
	status.Supervised = false

	startedAt := ReadLockStartedAt(projectRoot, status.Name)
	if !startedAt.IsZero() && status.StartedAt.IsZero() {
		status.StartedAt = startedAt
	}

	recorded := BinaryFingerprint{
		Path:    status.BinaryPath,
		Version: status.BinaryVersion,
		Mtime:   status.BinaryMtime,
		SHA256:  status.BinarySHA256,
	}
	if IsBinaryStale(recorded, startedAt, current) {
		status.StaleBinary = true
		status.Hint = "Running outside overseer on a stale binary; adopt and upgrade with 'zqk daemon recycle' (or 'zqk daemon run')."
	} else {
		status.Hint = "Running outside overseer; adopt with 'zqk daemon recycle', 'zqk daemon start', or 'zqk daemon run'."
	}
}
