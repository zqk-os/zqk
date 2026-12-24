package overseer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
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
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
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
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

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

// IsRunningActualState reports whether state represents a running daemon
// (either supervised or unsupervised).
func IsRunningActualState(state ActualState) bool {
	return state == ActualStateRunning || strings.HasPrefix(string(state), string(ActualStateRunning)+" ")
}

func unsupervisedAdoptHint() string {
	return fmt.Sprintf("running unsupervised; run '%s' to adopt", paths.CLIUsage("daemon", "recycle"))
}

// EnrichDaemonStatus probes project-local singleton locks for unsupervised daemons
// and evaluates binary staleness against current.
func EnrichDaemonStatus(projectRoot string, status *DaemonStatus, current BinaryFingerprint) {
	EnrichDaemonStatusWithOptions(projectRoot, status, current, false)
}

// EnrichDaemonStatusWithOptions probes project-local singleton locks and evaluates
// binary staleness against current. When overseerUnverifiable is true (e.g. inside
// an OS sandbox where overseer inspection is denied), running daemons are never
// misclassified as unsupervised and recycle is never recommended.
func EnrichDaemonStatusWithOptions(projectRoot string, status *DaemonStatus, current BinaryFingerprint, overseerUnverifiable bool) {
	if status == nil {
		return
	}

	recycleCmd := paths.CLIUsage("daemon", "recycle")
	restartCmd := paths.CLIUsage("daemon", "restart")
	runCmd := paths.CLIUsage("daemon", "run")
	startCmd := paths.CLIUsage("daemon", "start")

	if status.ActualState == ActualStateRunning {
		enrichRunningDaemonStatus(status, current, overseerUnverifiable, recycleCmd, restartCmd)
		return
	}

	// Not actively supervised via live IPC: check project-local singleton lock.
	running, pid, err := singleton.IsDaemonRunning(projectRoot, status.Name)
	if err != nil || !running {
		enrichStoppedOrUnverifiableDaemonStatus(projectRoot, status, overseerUnverifiable)
		return
	}

	startedAt := ReadLockStartedAt(projectRoot, status.Name)
	if !startedAt.IsZero() && status.StartedAt.IsZero() {
		status.StartedAt = startedAt
	}

	if overseerUnverifiable {
		status.ActualState = FormatSupervisionUnverifiableState(pid)
		status.PID = pid
		status.Supervised = false
		status.Hint = "Cannot verify overseer supervision from this environment (likely OS sandbox); daemon lock is active."
		return
	}

	status.ActualState = FormatUnsupervisedState(pid)
	status.PID = pid
	status.Supervised = false

	recorded := BinaryFingerprint{
		Path:    status.BinaryPath,
		Version: status.BinaryVersion,
		Mtime:   status.BinaryMtime,
		SHA256:  status.BinarySHA256,
	}
	if IsBinaryStale(recorded, startedAt, current) {
		status.StaleBinary = true
		status.Hint = fmt.Sprintf("Running outside overseer on a stale binary; adopt and upgrade with '%s' (or '%s').", recycleCmd, runCmd)
	} else {
		status.Hint = fmt.Sprintf("Running outside overseer; adopt with '%s', '%s', or '%s'.", recycleCmd, startCmd, runCmd)
	}
}

func enrichRunningDaemonStatus(status *DaemonStatus, current BinaryFingerprint, overseerUnverifiable bool, recycleCmd, restartCmd string) {
	hasSupervisedMetadata := status.Supervised ||
		status.PGID > 0 ||
		status.BinaryPath != "" ||
		status.BinaryVersion != "" ||
		status.BinaryMtime != 0 ||
		status.BinarySHA256 != ""
	if !hasSupervisedMetadata {
		status.Supervised = false
		if !overseerUnverifiable && status.DesiredState == DesiredStateEnabled && status.Hint == "" {
			status.Hint = unsupervisedAdoptHint()
		}
		return
	}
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
			status.Hint = fmt.Sprintf("Running on stale binary; run '%s' or '%s' to upgrade.", recycleCmd, restartCmd)
		}
	}
}

func enrichStoppedOrUnverifiableDaemonStatus(projectRoot string, status *DaemonStatus, overseerUnverifiable bool) {
	status.Supervised = false
	// Check if a lock file names a PID whose liveness cannot be verified due to EPERM/sandbox.
	lockPath := singleton.LockFilePath(projectRoot, status.Name)
	if meta, metaErr := singleton.ReadLockMetadata(lockPath); metaErr == nil && meta != nil &&
		meta.PID > 0 && !singleton.IsForeignLock(meta.ProjectRoot, projectRoot) {
		procState, probeErr := ProbeProcess(meta.PID)
		if procState == ProcessStateUnverifiable {
			status.ActualState = ActualStateUnknown
			status.PID = meta.PID
			status.Hint = fmt.Sprintf("pid %d recorded in the lock file; liveness not checkable here", meta.PID)
			return
		}
		if probeErr != nil && procState != ProcessStateDead {
			logging.LogSwallowedError(probeErr)
		}
	}
	if overseerUnverifiable {
		status.ActualState = ActualStateUnknown
		if status.Hint == "" {
			status.Hint = "Cannot inspect daemon state from this environment (overseer unreachable)."
		}
		return
	}
	if IsRunningActualState(status.ActualState) && status.DesiredState == DesiredStateEnabled && status.Hint == "" {
		status.Hint = unsupervisedAdoptHint()
	}
}
