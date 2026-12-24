package overseer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/service"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// OverseerServiceSpec constructs the canonical ServiceSpec for the unified overseer process.
func OverseerServiceSpec(absRoot, binaryPath string) service.ServiceSpec {
	bin := binaryPath
	if bin == "" {
		bin = hostservice.ResolveServiceDaemonBinary(absRoot, "overseer")
	}

	envPath := zqkenv.OSPath().Get()
	if envPath == "" {
		envPath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	}
	home, homeErr := fileutil.UserHomeDir()
	if homeErr != nil {
		logging.LogSwallowedError(homeErr)
	}

	stdoutLog, stderrLog := overseerLaunchdLogPaths(absRoot)

	unitID := OverseerLaunchAgentLabel
	if strings.TrimSpace(absRoot) != "" {
		unitID = OverseerUnitLabel(absRoot)
	}

	return service.ServiceSpec{
		ID:          unitID,
		DisplayName: "ZQK Process Group Overseer",
		Description: "Project-scoped host supervisor managing all ZQK background daemons under a unified process group.",
		Executable:  bin,
		Arguments:   []string{"daemon", "run", "--timeout", "0"},
		WorkingDir:  absRoot,
		Environment: map[string]string{
			"HOME":                      home,
			"PATH":                      envPath,
			zqkenv.ProjectRoot().Name(): absRoot,
			zqkenv.IsDaemon().Name():    "1",
		},
		StandardOutPath:   stdoutLog,
		StandardErrorPath: stderrLog,
		RunAtLoad:         true,
		KeepAlive:         true,
		RestartPolicy:     service.RestartOnFailure,
	}
}

const (
	// OverseerLaunchAgentLabel is the canonical macOS launchd label for the solitary overseer daemon.
	OverseerLaunchAgentLabel = "com.zqk.overseer"
)

// LaunchAgentStatus captures the host launchd state for the overseer.
type LaunchAgentStatus struct {
	Label        string   `json:"label"`
	PlistPath    string   `json:"plist_path"`
	Installed    bool     `json:"installed"`
	Loaded       bool     `json:"loaded"`
	Running      bool     `json:"running"`
	PID          int      `json:"pid,omitempty"`
	CleanedUnits []string `json:"cleaned_legacy_units,omitempty"`
}

// RootID returns a stable identifier for a project root directory.
func RootID(absRoot string) string {
	canon := filepath.Clean(absRoot)
	sum := sha256.Sum256([]byte(brand.ExecutableName() + "\x00" + canon))
	return hex.EncodeToString(sum[:8])
}

// OverseerUnitLabel returns the OS service unit label for the root directory.
func OverseerUnitLabel(absRoot string) string {
	return "com." + brand.ExecutableName() + ".overseer." + RootID(absRoot)
}

// ResolveOverseerLabelForRoot returns the per-root overseer label when projectRoot is non-empty,
// falling back to OverseerLaunchAgentLabel when empty.
func ResolveOverseerLabelForRoot(projectRoot string) string {
	if strings.TrimSpace(projectRoot) == "" {
		return OverseerLaunchAgentLabel
	}
	if abs, err := filepath.Abs(projectRoot); err == nil {
		return OverseerUnitLabel(abs)
	}
	return OverseerUnitLabel(projectRoot)
}

// IsOverseerLabel returns true if label belongs to either the legacy solitary overseer
// or any per-project-root overseer unit (com.<brand>.overseer.<hash>).
func IsOverseerLabel(label string) bool {
	if label == OverseerLaunchAgentLabel {
		return true
	}
	prefix := "com." + brand.ExecutableName() + ".overseer."
	return strings.HasPrefix(label, prefix) && len(label) > len(prefix)
}

// ShouldCleanLegacyPlistForRoot determines whether a legacy per-daemon LaunchAgent
// belongs to targetAbsRoot and should be cleaned up during service install/uninstall.
// Peer projects' live LaunchAgents and all overseer units are strictly preserved (#1503).
func ShouldCleanLegacyPlistForRoot(label, plistWorkingDir, targetAbsRoot string) bool {
	if IsOverseerLabel(label) {
		return false
	}
	isLegacyKind := strings.HasPrefix(label, "com.zqk.scheduler.") ||
		strings.HasPrefix(label, "com.zqk.privileged-writer") ||
		strings.HasPrefix(label, "com.zqk.mcp") ||
		strings.HasPrefix(label, "com.zqk.mesh.")
	if !isLegacyKind {
		return false
	}
	// Mesh seat-worker labels use the dedicated zombie/sovereignty check.
	parsed := hostservice.ParseMeshSeatWorkerLabel(label)
	if parsed.Valid {
		if targetAbsRoot != "" && plistWorkingDir != "" {
			if filepath.Clean(plistWorkingDir) == filepath.Clean(targetAbsRoot) {
				return true
			}
			// Never touch another live project's seat-worker unit.
			return false
		}
		return hostservice.ShouldCleanupLegacyMeshLabel(label, plistWorkingDir)
	}
	if strings.HasPrefix(label, "com.zqk.mesh.") {
		if targetAbsRoot != "" && plistWorkingDir != "" && filepath.Clean(plistWorkingDir) != filepath.Clean(targetAbsRoot) {
			return false
		}
		return hostservice.ShouldCleanupLegacyMeshLabel(label, plistWorkingDir)
	}
	// When scoped to a specific project root, only clean legacy units belonging to that root
	// (matching WorkingDirectory or RootID suffix) so foreign projects are untouched.
	if strings.TrimSpace(targetAbsRoot) != "" {
		cleanTarget := filepath.Clean(targetAbsRoot)
		if strings.TrimSpace(plistWorkingDir) != "" {
			return filepath.Clean(plistWorkingDir) == cleanTarget
		}
		rootID := RootID(cleanTarget)
		return strings.Contains(label, rootID)
	}
	return true
}

func escapePlistText(s string) string {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		logging.LogSwallowedError(err)
	}
	return b.String()
}

func sanitizeSystemdLine(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func quoteSystemdArg(s string) string {
	clean := sanitizeSystemdLine(s)
	if strings.ContainsAny(clean, " \t\"'\\") {
		return strconv.Quote(clean)
	}
	return clean
}

// GenerateLaunchdPlist returns the launchd plist definition for the overseer.
func GenerateLaunchdPlist(absRoot, exePath string) string {
	label := OverseerUnitLabel(absRoot)
	stdout := filepath.Join(absRoot, paths.ProjectDataDir, paths.LogsDir, "overseer.stdout.log")
	stderr := filepath.Join(absRoot, paths.ProjectDataDir, paths.LogsDir, "overseer.stderr.log")
	home, homeErr := fileutil.UserHomeDir()
	if homeErr != nil {
		logging.LogSwallowedError(homeErr)
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>daemon</string>
    <string>run</string>
  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>%s</string>
    <key>ZQK_PROJECT_ROOT</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, escapePlistText(label), escapePlistText(exePath), escapePlistText(absRoot), escapePlistText(home), escapePlistText(absRoot), escapePlistText(stdout), escapePlistText(stderr))
}

// GenerateSystemdService returns the systemd unit definition for the overseer.
func GenerateSystemdService(absRoot, exePath string) string {
	cleanRoot := sanitizeSystemdLine(absRoot)
	stdout := sanitizeSystemdLine(filepath.Join(cleanRoot, paths.ProjectDataDir, paths.LogsDir, "overseer.stdout.log"))
	stderr := sanitizeSystemdLine(filepath.Join(cleanRoot, paths.ProjectDataDir, paths.LogsDir, "overseer.stderr.log"))
	envVal := quoteSystemdArg("ZQK_PROJECT_ROOT=" + cleanRoot)

	return fmt.Sprintf(`[Unit]
Description=ZQK Process Group Overseer (%s)
After=network.target

[Service]
Type=simple
WorkingDirectory=%s
ExecStart=%s daemon run
Restart=on-failure
RestartSec=5s
KillMode=process
StandardOutput=append:%s
StandardError=append:%s
Environment=%s

[Install]
WantedBy=default.target
`, cleanRoot, cleanRoot, quoteSystemdArg(exePath), stdout, stderr, envVal)
}

func overseerLaunchdLogPaths(absRoot string) (stdoutLog, stderrLog string) {
	logsDir := filepath.Join(absRoot, paths.ProjectDataDir, paths.LogsDir)
	return filepath.Join(logsDir, "overseer.launchd.out"), filepath.Join(logsDir, "overseer.launchd.err")
}
