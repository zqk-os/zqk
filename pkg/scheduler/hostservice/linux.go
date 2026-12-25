package hostservice

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// LinuxAdapter manages systemd --user units for per-root scheduler daemons.
type LinuxAdapter struct{}

var systemctlRunner func(args ...string) ([]byte, error)

var systemctlCmd = func(args ...string) error {
	if systemctlRunner != nil {
		_, err := systemctlRunner(args...)
		return err
	}
	if isHostServiceLiveDisabled() || runtime.GOOS != "linux" {
		return nil
	}
	return execwrap.Command("systemctl", args...).Run()
}

var systemctlOutput = func(args ...string) ([]byte, error) {
	if systemctlRunner != nil {
		return systemctlRunner(args...)
	}
	if isHostServiceLiveDisabled() || runtime.GOOS != "linux" {
		return []byte("inactive"), nil
	}
	return execwrap.Command("systemctl", args...).CombinedOutput()
}

func runSystemctlBestEffort(args ...string) {
	if err := systemctlCmd(args...); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (LinuxAdapter) unitPath(e Entry) string {
	home := resolveUserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", e.UnitLabel+".service")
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

func (a LinuxAdapter) Install(e Entry) error {
	path := a.unitPath(e)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return errfmt.Newf("mkdir systemd user units").Wrap(err)
	}
	cleanRoot := sanitizeSystemdLine(e.AbsRoot)
	envVal := quoteSystemdArg(zqkenv.ProjectRoot().Name() + "=" + cleanRoot)
	body := fmt.Sprintf(`[Unit]
Description=ZQK scheduler for %s
After=default.target

[Service]
Type=simple
WorkingDirectory=%s
Environment=%s
ExecStart=%s scheduler start --foreground
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, cleanRoot, cleanRoot, envVal, quoteSystemdArg(e.BinaryRef))
	if err := fileutil.WriteFile(path, []byte(body), paths.FilePerm644); err != nil {
		return errfmt.Newf("write systemd unit").Wrap(err)
	}
	if (isHostServiceLiveDisabled() || runtime.GOOS != "linux") && systemctlRunner == nil {
		return nil
	}
	runSystemctlBestEffort("--user", "daemon-reload")
	if err := systemctlCmd("--user", "enable", "--now", e.UnitLabel+".service"); err != nil {
		return errfmt.Newf("systemctl enable --now").Wrap(err)
	}
	return nil
}

func (a LinuxAdapter) Uninstall(e Entry) error {
	if (isHostServiceLiveDisabled() || runtime.GOOS != "linux") && systemctlRunner == nil {
		removeFileBestEffort(a.unitPath(e))
		return nil
	}
	runSystemctlBestEffort("--user", "disable", "--now", e.UnitLabel+".service")
	removeFileBestEffort(a.unitPath(e))
	runSystemctlBestEffort("--user", "daemon-reload")
	return nil
}

func (a LinuxAdapter) Start(e Entry) error {
	if (isHostServiceLiveDisabled() || runtime.GOOS != "linux") && systemctlRunner == nil {
		return nil
	}
	// Match desired_state=enabled: re-enable unit then start.
	if err := systemctlCmd("--user", "enable", "--now", e.UnitLabel+".service"); err != nil {
		if err2 := systemctlCmd("--user", "start", e.UnitLabel+".service"); err2 != nil {
			return errfmt.Newf("systemctl enable --now / start").Wrap(err)
		}
	}
	return nil
}

func (a LinuxAdapter) Stop(e Entry) error {
	if (isHostServiceLiveDisabled() || runtime.GOOS != "linux") && systemctlRunner == nil {
		return nil
	}
	// stop + disable so Restart=on-failure cannot race and desired_state=disabled sticks.
	runSystemctlBestEffort("--user", "stop", e.UnitLabel+".service")
	if err := systemctlCmd("--user", "disable", e.UnitLabel+".service"); err != nil {
		return errfmt.Newf("systemctl disable").Wrap(err)
	}
	return nil
}

func (a LinuxAdapter) Status(e Entry) (string, error) {
	if (isHostServiceLiveDisabled() || runtime.GOOS != "linux") && systemctlRunner == nil {
		return "inactive", nil
	}
	out, err := systemctlOutput("--user", "is-active", e.UnitLabel+".service")
	s := strings.TrimSpace(string(out))
	if err != nil {
		if s == "" {
			s = "inactive"
		}
		return s, nil
	}
	return s, nil
}
