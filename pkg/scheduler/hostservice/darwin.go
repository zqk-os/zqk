package hostservice

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var isTestingProcess = testing.Testing

// isHostServiceLiveDisabled returns true if live host launchctl operations
// should be suppressed (e.g. during automated test execution or explicit env disable)
// to prevent tearing down the operator's active desktop/GUI session.
func isHostServiceLiveDisabled() bool {
	if isTestingProcess() {
		return true
	}
	if os.Getenv("ZQK_DISABLE_HOSTSERVICE_MUTATION") != "" {
		return true
	}
	return false
}

var launchctlRunner func(args ...string) ([]byte, error)

var launchctlCmd = func(args ...string) error {
	if launchctlRunner != nil {
		_, err := launchctlRunner(args...)
		return err
	}
	if isHostServiceLiveDisabled() {
		return nil
	}
	return execwrap.Command("launchctl", args...).Run()
}

var launchctlOutput = func(args ...string) ([]byte, error) {
	if launchctlRunner != nil {
		return launchctlRunner(args...)
	}
	if isHostServiceLiveDisabled() {
		return []byte{}, nil
	}
	return execwrap.Command("launchctl", args...).CombinedOutput()
}

// DarwinAdapter manages LaunchAgents for per-root scheduler daemons.
type DarwinAdapter struct{}

// keepAlivePlistXML is crash-only KeepAlive (SuccessfulExit=false).
// Unconditional <true/> overrides intentional `scheduler stop` via launchd.
func keepAlivePlistXML() string {
	return `  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>`
}

func runLaunchctlBestEffort(args ...string) {
	if err := launchctlCmd(args...); err != nil {
		logging.LogSwallowedError(err)
	}
}

func escapePlistText(s string) string {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		logging.LogSwallowedError(err)
		return s
	}
	return b.String()
}

func schedulerEnvironmentPlistXML(e Entry) string {
	home := resolveUserHomeDir()
	path := zqkenv.OSPath().Get()
	return fmt.Sprintf(`  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>%s</string>
    <key>PATH</key>
    <string>%s</string>
    <key>%s</key>
    <string>%s</string>
    <key>%s</key>
    <string>1</string>
  </dict>`, escapePlistText(home), escapePlistText(path), escapePlistText(zqkenv.ProjectRoot().Name()), escapePlistText(e.AbsRoot), escapePlistText(zqkenv.SchedulerDaemonMode().Name()))
}

func (DarwinAdapter) plistPath(e Entry) string {
	home := resolveUserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", e.UnitLabel+".plist")
}

func (a DarwinAdapter) Install(e Entry) error {
	plist := a.plistPath(e)
	if err := fileutil.MkdirAll(filepath.Dir(plist), paths.DirPerm755); err != nil {
		return errfmt.Newf("mkdir LaunchAgents").Wrap(err)
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>scheduler</string>
    <string>start</string>
    <string>--foreground</string>
  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
%s
  <key>RunAtLoad</key>
  <true/>
%s
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, escapePlistText(e.UnitLabel), escapePlistText(e.BinaryRef), escapePlistText(e.AbsRoot), schedulerEnvironmentPlistXML(e),
		keepAlivePlistXML(),
		escapePlistText(filepath.Join(e.AbsRoot, paths.ProjectDataDir, paths.LogsDir, "scheduler-service.stdout.log")),
		escapePlistText(filepath.Join(e.AbsRoot, paths.ProjectDataDir, paths.LogsDir, "scheduler-service.stderr.log")),
	)
	if err := fileutil.MkdirAll(filepath.Join(e.AbsRoot, paths.ProjectDataDir, paths.LogsDir), paths.DirPerm755); err != nil {
		return errfmt.Newf("mkdir scheduler service logs").Wrap(err)
	}
	if err := fileutil.WriteFile(plist, []byte(body), paths.FilePerm644); err != nil {
		return errfmt.Newf("write LaunchAgent plist").Wrap(err)
	}
	if isHostServiceLiveDisabled() && launchctlRunner == nil {
		return nil
	}
	runLaunchctlBestEffort("bootout", "gui/"+uid(), plist)
	if err := launchctlCmd("bootstrap", "gui/"+uid(), plist); err != nil {
		// Older macOS: load
		if err2 := launchctlCmd("load", "-w", plist); err2 != nil {
			return errfmt.Newf("launchctl bootstrap/load").Wrap(err)
		}
	}
	return nil
}

func (a DarwinAdapter) Uninstall(e Entry) error {
	if strings.TrimSpace(e.UnitLabel) == "" {
		return nil
	}
	plist := a.plistPath(e)
	if isHostServiceLiveDisabled() && launchctlRunner == nil {
		removeFileBestEffort(plist)
		return nil
	}
	if fi, err := fileutil.Stat(plist); err == nil && !fi.IsDir() {
		runLaunchctlBestEffort("bootout", "gui/"+uid(), plist)
		runLaunchctlBestEffort("unload", "-w", plist)
	}
	removeFileBestEffort(plist)
	return nil
}

func (a DarwinAdapter) prepareUnitControl(e Entry) (plist, domain string, err error) {
	if strings.TrimSpace(e.UnitLabel) == "" {
		return "", "", errfmt.Errorf("empty unit label")
	}
	if err := refuseIfCallerDescendsFromUnit(e); err != nil {
		return "", "", err
	}
	return a.plistPath(e), "gui/" + uid(), nil
}

func (a DarwinAdapter) withUnitControl(e Entry, fn func(plist, domain, target string) error) error {
	plist, domain, err := a.prepareUnitControl(e)
	if err != nil {
		return err
	}
	if isHostServiceLiveDisabled() && launchctlRunner == nil {
		return nil
	}
	return fn(plist, domain, domain+"/"+e.UnitLabel)
}

func (a DarwinAdapter) Start(e Entry) error {
	return a.withUnitControl(e, func(plist, domain, target string) error {
		// Stop boots the job out of the domain; Start must bootstrap again.
		if err := launchctlCmd("bootstrap", domain, plist); err != nil {
			// Already loaded, or older macOS load path.
			runLaunchctlBestEffort("load", "-w", plist)
		}
		if err := launchctlCmd("kickstart", "-k", target); err != nil {
			if err2 := launchctlCmd("start", e.UnitLabel); err2 != nil {
				return errfmt.Newf("launchctl kickstart/start").Wrap(err)
			}
		}
		return nil
	})
}

func (a DarwinAdapter) Stop(e Entry) error {
	return a.withUnitControl(e, func(plist, domain, target string) error {
		// Graceful signal first when the job is still in the domain.
		runLaunchctlBestEffort("kill", "SIGTERM", target)
		// bootout (not launchctl stop): KeepAlive SuccessfulExit=false respawns after
		// non-zero signal exits, so plain stop looks successful then immediately runs again.
		// intentional disable vs crash-only KeepAlive.
		if fi, err := fileutil.Stat(plist); err == nil && !fi.IsDir() {
			if err := launchctlCmd("bootout", domain, plist); err != nil {
				runLaunchctlBestEffort("bootout", target)
				runLaunchctlBestEffort("unload", "-w", plist)
			}
		} else {
			runLaunchctlBestEffort("bootout", target)
		}
		st, statusErr := a.Status(e)
		if statusErr != nil {
			logging.LogSwallowedError(statusErr)
		}
		if st == "running" {
			return errfmt.Errorf("scheduler host unit still running after stop: %s", e.UnitLabel)
		}
		return nil
	})
}

func (a DarwinAdapter) Status(e Entry) (string, error) {
	if strings.TrimSpace(e.UnitLabel) == "" || (isHostServiceLiveDisabled() && launchctlRunner == nil) {
		return "stopped", nil
	}
	out, err := launchctlOutput("print", "gui/"+uid()+"/"+e.UnitLabel)
	if err != nil {
		logging.LogSwallowedError(err)
		return "stopped", nil
	}
	s := string(out)
	if strings.Contains(s, "state = running") || strings.Contains(s, "pid =") {
		return "running", nil
	}
	return "installed", nil
}

func uid() string {
	return fmt.Sprintf("%d", os.Getuid())
}
