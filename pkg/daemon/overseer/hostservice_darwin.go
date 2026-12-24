//go:build darwin
// +build darwin

package overseer

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func currentUID() string {
	return strconv.Itoa(os.Getuid())
}

// LaunchAgentsDir returns the path to ~/Library/LaunchAgents (or ZQK_LAUNCH_AGENTS_DIR).
func LaunchAgentsDir() (string, error) {
	return hostservice.LaunchAgentsDir()
}

// CleanLegacyLaunchAgents scans ~/Library/LaunchAgents, unloads, and removes superseded
// per-daemon LaunchAgents. Root-scoped mesh seat-workers for live foreign roots are preserved.
func CleanLegacyLaunchAgents() ([]string, error) {
	return CleanLegacyLaunchAgentsForRoot("")
}

// CleanLegacyLaunchAgentsForRoot unloads and removes superseded legacy per-daemon LaunchAgents
// scoped to projectRoot (when non-empty), strictly preserving peer projects' overseer and mesh units (#1503).
func CleanLegacyLaunchAgentsForRoot(projectRoot string) ([]string, error) {
	dir, err := LaunchAgentsDir()
	if err != nil {
		return nil, err
	}
	if _, err := fileutil.Stat(dir); err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("stat LaunchAgents dir %s", dir).Wrap(err)
	}

	absTarget := ""
	if strings.TrimSpace(projectRoot) != "" {
		if abs, aerr := filepath.Abs(projectRoot); aerr == nil {
			absTarget = abs
		} else {
			absTarget = filepath.Clean(projectRoot)
		}
	}

	var cleaned []string
	uid := currentUID()

	cleanInDir := func(d string) {
		entries, err := fileutil.ReadDir(d)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".plist") || !strings.HasPrefix(name, "com.zqk.") {
				continue
			}
			label := strings.TrimSuffix(name, ".plist")
			plistPath := filepath.Join(d, name)
			wd := plistWorkingDirectoryHint(plistPath)
			if !ShouldCleanLegacyPlistForRoot(label, wd, absTarget) {
				continue
			}

			bootoutAndUnloadLaunchAgentForLabel(uid, label, plistPath)
			if rmErr := fileutil.Remove(plistPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				logging.LogSwallowedError(rmErr)
			}
			cleaned = append(cleaned, label)
		}
	}

	cleanInDir(dir)
	cleanInDir(filepath.Join(dir, "disabled"))

	// Only run host-wide zombie GC when not strictly scoped to a single project root.
	if absTarget == "" {
		if zombies, zerr := hostservice.GCMeshSeatWorkerZombies(); zerr == nil {
			for _, z := range zombies {
				cleaned = append(cleaned, z.Label)
			}
		}
	}

	return cleaned, nil
}

func plistWorkingDirectoryHint(plistPath string) string {
	return hostservice.PlistWorkingDirectory(plistPath)
}

func bootoutAndUnloadLaunchAgentForLabel(uid, label, plistPath string) {
	if err := execwrap.Command("launchctl", "bootout", "gui/"+uid+"/"+label).Run(); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := execwrap.Command("launchctl", "bootout", "gui/"+uid, plistPath).Run(); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := execwrap.Command("launchctl", "unload", "-w", plistPath).Run(); err != nil {
		logging.LogSwallowedError(err)
	}
}

// InstallOverseerLaunchAgent writes a project-scoped LaunchAgent plist (com.zqk.overseer.<root_hash>)
// and bootstraps it under macOS launchd without clobbering peer projects (#1503).
func InstallOverseerLaunchAgent(projectRoot, binaryPath string) (*LaunchAgentStatus, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}

	cleaned, err := CleanLegacyLaunchAgentsForRoot(absRoot)
	if err != nil {
		return nil, errfmt.Newf("clean legacy launchagents").Wrap(err)
	}

	dir, err := LaunchAgentsDir()
	if err != nil {
		return nil, err
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return nil, errfmt.Newf("mkdir %s", dir).Wrap(err)
	}

	label := OverseerUnitLabel(absRoot)

	bin := binaryPath
	if bin == "" {
		candidate := filepath.Join(absRoot, "bin", "zqk")
		if fileutil.Exists(candidate) {
			bin = candidate
		} else {
			bin = "zqk"
		}
	}

	logsDir := filepath.Join(absRoot, paths.ProjectDataDir, paths.LogsDir)
	if mkdirErr := fileutil.MkdirAll(logsDir, paths.DirPerm755); mkdirErr != nil {
		logging.LogSwallowedError(mkdirErr)
	}

	plistBody := overseerLaunchdPlistBody(absRoot, bin)

	plistPath := filepath.Join(dir, label+".plist")
	if err := fileutil.WriteFile(plistPath, []byte(plistBody), paths.FilePerm600); err != nil {
		return nil, errfmt.Newf("write %s", plistPath).Wrap(err)
	}

	uid := currentUID()
	bootoutAndUnloadLaunchAgentForLabel(uid, label, plistPath)

	if err := execwrap.Command("launchctl", "bootstrap", "gui/"+uid, plistPath).Run(); err != nil {
		if err2 := execwrap.Command("launchctl", "load", "-w", plistPath).Run(); err2 != nil {
			return nil, errfmt.Newf("bootstrap/load launchagent %s", plistPath).Wrap(err)
		}
	}

	st, statusErr := StatusOverseerLaunchAgentForRoot(absRoot)
	if statusErr != nil {
		return st, statusErr
	}
	if st != nil {
		st.CleanedUnits = cleaned
		return st, nil
	}

	return &LaunchAgentStatus{
		Label:        label,
		PlistPath:    plistPath,
		Installed:    true,
		Loaded:       true,
		CleanedUnits: cleaned,
	}, nil
}

// UninstallOverseerLaunchAgent unloads and removes the legacy global overseer LaunchAgent.
func UninstallOverseerLaunchAgent() error {
	return UninstallOverseerLaunchAgentForRoot("")
}

// UninstallOverseerLaunchAgentForRoot unloads and removes the project-scoped overseer LaunchAgent.
func UninstallOverseerLaunchAgentForRoot(projectRoot string) error {
	dir, err := LaunchAgentsDir()
	if err != nil {
		return err
	}
	label := ResolveOverseerLabelForRoot(projectRoot)
	plistPath := filepath.Join(dir, label+".plist")
	uid := currentUID()

	bootoutAndUnloadLaunchAgentForLabel(uid, label, plistPath)
	if rmErr := fileutil.Remove(plistPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}
	return nil
}

// StatusOverseerLaunchAgent returns the status of the legacy global overseer LaunchAgent.
func StatusOverseerLaunchAgent() (*LaunchAgentStatus, error) {
	return StatusOverseerLaunchAgentForRoot("")
}

// StatusOverseerLaunchAgentForRoot returns the status of the project-scoped overseer LaunchAgent.
func StatusOverseerLaunchAgentForRoot(projectRoot string) (*LaunchAgentStatus, error) {
	dir, err := LaunchAgentsDir()
	if err != nil {
		return nil, err
	}
	label := ResolveOverseerLabelForRoot(projectRoot)
	plistPath := filepath.Join(dir, label+".plist")
	installed := fileutil.Exists(plistPath)

	st := &LaunchAgentStatus{
		Label:     label,
		PlistPath: plistPath,
		Installed: installed,
	}

	out, err := execwrap.Command("launchctl", "list").Output()
	if err != nil {
		return st, errfmt.Errorf("launchctl list failed while checking launch agent %s: %w", label, err)
	}

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == label {
			st.Loaded = true
			if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 {
				st.Running = true
				st.PID = pid
			}
			break
		}
	}

	return st, nil
}

// overseerLaunchdPlistBody renders the project-scoped overseer LaunchAgent.
// Daemons authenticate via signed credentials; ZQK_API_KEY is omitted so a bare
// ACC-* value cannot fail closed every scheduler job.
func overseerLaunchdPlistBody(absRoot, bin string) string {
	label := OverseerUnitLabel(absRoot)
	home, homeErr := fileutil.UserHomeDir()
	if homeErr != nil {
		logging.LogSwallowedError(homeErr)
	}
	envPath := zqkenv.OSPath().Get()
	if envPath == "" {
		envPath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	}
	stdoutLog, stderrLog := overseerLaunchdLogPaths(absRoot)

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
    <string>--timeout</string>
    <string>0</string>
  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>%s</string>
    <key>PATH</key>
    <string>%s</string>
    <key>ZQK_PROJECT_ROOT</key>
    <string>%s</string>
    <key>ZQK_IS_DAEMON</key>
    <string>1</string>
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
`, label, bin, absRoot, home, envPath, absRoot, stdoutLog, stderrLog)
}
