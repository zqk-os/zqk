package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SystemdAdapter implements ServiceAdapter using Linux systemd (user or system mode).
type SystemdAdapter struct {
	// UnitDir overrides the default systemd unit file directory (useful for tests).
	UnitDir string

	// UserMode specifies if systemctl --user is used instead of system-wide units.
	UserMode bool

	// AvailableFunc optionally overrides IsAvailable for hermetic testing.
	AvailableFunc func() bool

	// CommandRunner executes commands (defaults to exec.CommandContext).
	CommandRunner func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// NewSystemdAdapter creates a systemd adapter defaulting to user unit mode.
func NewSystemdAdapter(userMode bool) *SystemdAdapter {
	return &SystemdAdapter{
		UserMode:      userMode,
		CommandRunner: exec.CommandContext,
	}
}

func (a *SystemdAdapter) Name() string {
	return "systemd"
}

func (a *SystemdAdapter) IsAvailable() bool {
	if a.AvailableFunc != nil {
		return a.AvailableFunc()
	}
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

func (a *SystemdAdapter) getDir() (string, error) {
	if a.UnitDir != "" {
		return a.UnitDir, nil
	}
	if a.UserMode {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home directory: %w", err)
		}
		return filepath.Join(home, ".config", "systemd", "user"), nil
	}
	return "/etc/systemd/system", nil
}

func (a *SystemdAdapter) runCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	runner := a.CommandRunner
	if runner == nil {
		runner = exec.CommandContext
	}
	cmd := runner(ctx, name, args...)
	return cmd.CombinedOutput()
}

func (a *SystemdAdapter) systemctlArgs(extra ...string) []string {
	var args []string
	if a.UserMode {
		args = append(args, "--user")
	}
	return append(args, extra...)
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

func systemdDescription(spec ServiceSpec) string {
	if spec.DisplayName != "" {
		return sanitizeSystemdLine(spec.DisplayName)
	}
	if spec.Description != "" {
		return sanitizeSystemdLine(spec.Description)
	}
	return sanitizeSystemdLine(spec.ID)
}

func (a *SystemdAdapter) runSystemctlBestEffort(ctx context.Context, args ...string) {
	if _, err := a.runCmd(ctx, "systemctl", a.systemctlArgs(args...)...); err != nil {
		logging.LogSwallowedError(err)
	}
}

// UnitContent generates the standard systemd unit file content.
func (a *SystemdAdapter) UnitContent(spec ServiceSpec) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=%s\n", systemdDescription(spec))
	b.WriteString("After=network.target\n\n")

	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")

	execParts := []string{quoteSystemdArg(spec.Executable)}
	for _, arg := range spec.Arguments {
		execParts = append(execParts, quoteSystemdArg(arg))
	}
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(execParts, " "))

	if spec.WorkingDir != "" {
		fmt.Fprintf(&b, "WorkingDirectory=%s\n", sanitizeSystemdLine(spec.WorkingDir))
	}

	if len(spec.Environment) > 0 {
		keys := make([]string, 0, len(spec.Environment))
		for k := range spec.Environment {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "Environment=%s\n", strconv.Quote(sanitizeSystemdLine(k)+"="+sanitizeSystemdLine(spec.Environment[k])))
		}
	}

	if spec.StandardOutPath != "" {
		fmt.Fprintf(&b, "StandardOutput=append:%s\n", sanitizeSystemdLine(spec.StandardOutPath))
	}
	if spec.StandardErrorPath != "" {
		fmt.Fprintf(&b, "StandardError=append:%s\n", sanitizeSystemdLine(spec.StandardErrorPath))
	}

	restart := "on-failure"
	if spec.RestartPolicy == RestartAlways || spec.KeepAlive {
		restart = "always"
	} else if spec.RestartPolicy == RestartNever {
		restart = "no"
	}
	fmt.Fprintf(&b, "Restart=%s\n", restart)
	b.WriteString("RestartSec=5s\n\n")

	b.WriteString("[Install]\n")
	if a.UserMode {
		b.WriteString("WantedBy=default.target\n")
	} else {
		b.WriteString("WantedBy=multi-user.target\n")
	}

	return b.String()
}

func (a *SystemdAdapter) unitName(id string) string {
	if !strings.HasSuffix(id, ".service") {
		return id + ".service"
	}
	return id
}

func (a *SystemdAdapter) Install(ctx context.Context, spec ServiceSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if !a.IsAvailable() && a.UnitDir == "" {
		return ErrUnsupportedPlatform
	}

	dir, err := a.getDir()
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return fmt.Errorf("create unit dir %s: %w", dir, err)
	}

	unitFile := filepath.Join(dir, a.unitName(spec.ID))
	content := a.UnitContent(spec)
	if err := fileutil.WriteFile(unitFile, []byte(content), paths.FilePerm644); err != nil {
		return fmt.Errorf("write systemd unit %s: %w", unitFile, err)
	}

	if a.IsAvailable() {
		a.runSystemctlBestEffort(ctx, "daemon-reload")
		if spec.RunAtLoad {
			a.runSystemctlBestEffort(ctx, "enable", "--now", a.unitName(spec.ID))
		} else {
			a.runSystemctlBestEffort(ctx, "enable", a.unitName(spec.ID))
		}
	}

	return nil
}

func (a *SystemdAdapter) serviceUnitFile(id string) (string, error) {
	return resolveExistingServiceFile(id, a.unitName(id), a.getDir)
}

func (a *SystemdAdapter) systemctlAction(ctx context.Context, action, id string) error {
	if _, err := a.serviceUnitFile(id); err != nil {
		return err
	}
	if !a.IsAvailable() {
		return nil
	}
	if _, err := a.runCmd(ctx, "systemctl", a.systemctlArgs(action, a.unitName(id))...); err != nil {
		return fmt.Errorf("%s unit %s: %w", action, id, err)
	}
	return nil
}

func (a *SystemdAdapter) Uninstall(ctx context.Context, id string) error {
	if err := ValidateServiceID(id); err != nil {
		return err
	}
	unitFile, err := a.serviceUnitFile(id)
	if a.IsAvailable() {
		a.runSystemctlBestEffort(ctx, "disable", "--now", a.unitName(id))
		a.runSystemctlBestEffort(ctx, "daemon-reload")
	}
	if err != nil {
		return err
	}
	if removeErr := fileutil.Remove(unitFile); removeErr != nil && !os.IsNotExist(removeErr) {
		return fmt.Errorf("remove unit file %s: %w", unitFile, removeErr)
	}
	return nil
}

func (a *SystemdAdapter) Start(ctx context.Context, id string) error {
	return a.systemctlAction(ctx, "start", id)
}

func (a *SystemdAdapter) Stop(ctx context.Context, id string) error {
	return a.systemctlAction(ctx, "stop", id)
}

func (a *SystemdAdapter) Restart(ctx context.Context, id string) error {
	return a.systemctlAction(ctx, "restart", id)
}

func (a *SystemdAdapter) Status(ctx context.Context, id string) (ServiceStatus, error) {
	dir, err := a.getDir()
	st, shouldQuery, err := checkUnitFilePresent(dir, err, a.unitName(id), a.IsAvailable(), id)
	if err != nil || !shouldQuery {
		return st, err
	}

	out, err := a.runCmd(ctx, "systemctl", a.systemctlArgs("show", a.unitName(id), "--property=ActiveState,MainPID")...)
	if err != nil {
		return st, fmt.Errorf("show unit %s: %w", id, err)
	}

	props := strings.Split(string(out), "\n")
	for _, line := range props {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		switch parts[0] {
		case "ActiveState":
			if parts[1] == "active" {
				st.State = StateRunning
			} else {
				st.State = StateStopped
			}
		case "MainPID":
			if pid, err := strconv.Atoi(parts[1]); err == nil && pid > 0 {
				st.PID = pid
			}
		}
	}

	return st, nil
}

func (a *SystemdAdapter) CleanupLegacy(ctx context.Context, legacyIDs []string) ([]string, error) {
	dir, err := a.getDir()
	if err != nil {
		return nil, err
	}
	entries, err := readValidServiceDir(dir)
	if err != nil || entries == nil {
		return nil, err
	}

	targetSet := make(map[string]struct{}, len(legacyIDs))
	for _, id := range legacyIDs {
		targetSet[a.unitName(id)] = struct{}{}
		targetSet[id] = struct{}{}
	}

	var cleaned []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".service") {
			continue
		}
		rawName := strings.TrimSuffix(entry.Name(), ".service")
		if _, matches := targetSet[entry.Name()]; !matches {
			if _, matchesRaw := targetSet[rawName]; !matchesRaw {
				continue
			}
		}

		unitPath := filepath.Join(dir, entry.Name())
		if a.IsAvailable() {
			a.runSystemctlBestEffort(ctx, "disable", "--now", entry.Name())
		}
		if err := fileutil.Remove(unitPath); err != nil && !os.IsNotExist(err) {
			logging.LogSwallowedError(err)
		}
		cleaned = append(cleaned, rawName)
	}

	if a.IsAvailable() && len(cleaned) > 0 {
		a.runSystemctlBestEffort(ctx, "daemon-reload")
	}

	return cleaned, nil
}
