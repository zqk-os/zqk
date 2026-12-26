package service

import (
	"context"
	"encoding/xml"
	"errors"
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

// LaunchdAdapter implements ServiceAdapter using Apple's launchd daemon/agent system.
type LaunchdAdapter struct {
	// BaseDir overrides the default ~/Library/LaunchAgents directory if set (useful for tests).
	BaseDir string

	// AvailableFunc optionally overrides IsAvailable for hermetic testing.
	AvailableFunc func() bool

	// CommandRunner executes commands (defaults to exec.CommandContext).
	CommandRunner func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// NewLaunchdAdapter constructs a new LaunchdAdapter.
func NewLaunchdAdapter() *LaunchdAdapter {
	return &LaunchdAdapter{
		CommandRunner: exec.CommandContext,
	}
}

func (a *LaunchdAdapter) Name() string {
	return "launchd"
}

func (a *LaunchdAdapter) IsAvailable() bool {
	if a.AvailableFunc != nil {
		return a.AvailableFunc()
	}
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := exec.LookPath("launchctl")
	return err == nil
}

func (a *LaunchdAdapter) getDir() (string, error) {
	if a.BaseDir != "" {
		return a.BaseDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents"), nil
}

func (a *LaunchdAdapter) runCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	runner := a.CommandRunner
	if runner == nil {
		runner = exec.CommandContext
	}
	cmd := runner(ctx, name, args...)
	return cmd.CombinedOutput()
}

func escapePlistText(s string) string {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		logging.LogSwallowedError(err)
	}
	return b.String()
}

func (a *LaunchdAdapter) unloadService(ctx context.Context, uid, label, plistPath string) {
	cmds := [][]string{
		{"bootout", "gui/" + uid + "/" + label},
		{"bootout", "gui/" + uid, plistPath},
		{"unload", "-w", plistPath},
	}
	for _, args := range cmds {
		if _, err := a.runCmd(ctx, "launchctl", args...); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

// PlistContent generates the XML plist definition for a ServiceSpec.
func (a *LaunchdAdapter) PlistContent(spec ServiceSpec) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")

	// Label
	fmt.Fprintf(&b, "  <key>Label</key>\n  <string>%s</string>\n", escapePlistText(spec.ID))

	// ProgramArguments
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	fmt.Fprintf(&b, "    <string>%s</string>\n", escapePlistText(spec.Executable))
	for _, arg := range spec.Arguments {
		fmt.Fprintf(&b, "    <string>%s</string>\n", escapePlistText(arg))
	}
	b.WriteString("  </array>\n")

	// WorkingDirectory
	if spec.WorkingDir != "" {
		fmt.Fprintf(&b, "  <key>WorkingDirectory</key>\n  <string>%s</string>\n", escapePlistText(spec.WorkingDir))
	}

	// EnvironmentVariables (sorted keys for deterministic output)
	if len(spec.Environment) > 0 {
		b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		keys := make([]string, 0, len(spec.Environment))
		for k := range spec.Environment {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "    <key>%s</key>\n    <string>%s</string>\n", escapePlistText(k), escapePlistText(spec.Environment[k]))
		}
		b.WriteString("  </dict>\n")
	}

	// RunAtLoad
	if spec.RunAtLoad {
		b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	} else {
		b.WriteString("  <key>RunAtLoad</key>\n  <false/>\n")
	}

	// KeepAlive
	if spec.KeepAlive || spec.RestartPolicy == RestartAlways {
		b.WriteString("  <key>KeepAlive</key>\n  <true/>\n")
	} else if spec.RestartPolicy == RestartOnFailure {
		b.WriteString("  <key>KeepAlive</key>\n  <dict>\n    <key>SuccessfulExit</key>\n    <false/>\n  </dict>\n")
	}

	// StandardOutPath & StandardErrorPath
	if spec.StandardOutPath != "" {
		fmt.Fprintf(&b, "  <key>StandardOutPath</key>\n  <string>%s</string>\n", escapePlistText(spec.StandardOutPath))
	}
	if spec.StandardErrorPath != "" {
		fmt.Fprintf(&b, "  <key>StandardErrorPath</key>\n  <string>%s</string>\n", escapePlistText(spec.StandardErrorPath))
	}

	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func (a *LaunchdAdapter) Install(ctx context.Context, spec ServiceSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if !a.IsAvailable() && a.BaseDir == "" {
		return ErrUnsupportedPlatform
	}

	dir, err := a.getDir()
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return fmt.Errorf("create launchd dir %s: %w", dir, err)
	}

	plistPath := filepath.Join(dir, spec.ID+".plist")
	content := a.PlistContent(spec)
	if err := fileutil.WriteFile(plistPath, []byte(content), paths.FilePerm644); err != nil {
		return fmt.Errorf("write plist %s: %w", plistPath, err)
	}

	if a.IsAvailable() {
		uid := strconv.Itoa(os.Getuid())
		a.unloadService(ctx, uid, spec.ID, plistPath)

		if _, err := a.runCmd(ctx, "launchctl", "bootstrap", "gui/"+uid, plistPath); err != nil {
			if _, err2 := a.runCmd(ctx, "launchctl", "load", "-w", plistPath); err2 != nil {
				return fmt.Errorf("bootstrap/load plist %s: %w", plistPath, err)
			}
		}
	}

	return nil
}

func (a *LaunchdAdapter) servicePlistPath(id string) (string, error) {
	return resolveExistingServiceFile(id, id+".plist", a.getDir)
}

func (a *LaunchdAdapter) Uninstall(ctx context.Context, id string) error {
	if err := ValidateServiceID(id); err != nil {
		return err
	}
	dir, err := a.getDir()
	if err != nil {
		return err
	}
	plistPath := filepath.Join(dir, id+".plist")

	if a.IsAvailable() {
		uid := strconv.Itoa(os.Getuid())
		a.unloadService(ctx, uid, id, plistPath)
	}

	if _, err := fileutil.Stat(plistPath); os.IsNotExist(err) {
		return fmt.Errorf("%w: %s", ErrServiceNotFound, id)
	}

	if err := fileutil.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove plist %s: %w", plistPath, err)
	}
	return nil
}

func (a *LaunchdAdapter) launchctlTarget(id string) (string, bool, error) {
	if _, err := a.servicePlistPath(id); err != nil {
		return "", false, err
	}
	if !a.IsAvailable() {
		return "", false, nil
	}
	return strconv.Itoa(os.Getuid()), true, nil
}

func (a *LaunchdAdapter) Start(ctx context.Context, id string) error {
	uid, available, err := a.launchctlTarget(id)
	if err != nil || !available {
		return err
	}

	if _, err := a.runCmd(ctx, "launchctl", "kickstart", "-k", "gui/"+uid+"/"+id); err != nil {
		if _, err2 := a.runCmd(ctx, "launchctl", "start", id); err2 != nil {
			return fmt.Errorf("start service %s: %w", id, err)
		}
	}
	return nil
}

func (a *LaunchdAdapter) Stop(ctx context.Context, id string) error {
	uid, available, err := a.launchctlTarget(id)
	if err != nil || !available {
		return err
	}

	if _, err := a.runCmd(ctx, "launchctl", "kill", "SIGTERM", "gui/"+uid+"/"+id); err != nil {
		if _, err2 := a.runCmd(ctx, "launchctl", "stop", id); err2 != nil {
			return fmt.Errorf("stop service %s: %w", id, err)
		}
	}
	return nil
}

func (a *LaunchdAdapter) Restart(ctx context.Context, id string) error {
	if err := a.Stop(ctx, id); err != nil && !errors.Is(err, ErrServiceNotRunning) {
		// Ignore not running on restart
		logging.LogSwallowedError(err)
	}
	return a.Start(ctx, id)
}

func (a *LaunchdAdapter) Status(ctx context.Context, id string) (ServiceStatus, error) {
	dir, err := a.getDir()
	st, shouldQuery, err := checkUnitFilePresent(dir, err, id+".plist", a.IsAvailable(), id)
	if err != nil || !shouldQuery {
		return st, err
	}

	out, err := a.runCmd(ctx, "launchctl", "list")
	if err != nil {
		return st, fmt.Errorf("query launchctl list: %w", err)
	}

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == id {
			if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 {
				st.State = StateRunning
				st.PID = pid
			}
			break
		}
	}

	return st, nil
}

func (a *LaunchdAdapter) CleanupLegacy(ctx context.Context, legacyIDs []string) ([]string, error) {
	dir, err := a.getDir()
	if err != nil {
		return nil, err
	}
	targetSet, entries, err := initLegacyCleanup(dir, legacyIDs)
	if err != nil || entries == nil {
		return nil, err
	}

	var cleaned []string
	uid := strconv.Itoa(os.Getuid())

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".plist") {
			continue
		}
		label := strings.TrimSuffix(entry.Name(), ".plist")
		if _, matches := targetSet[label]; !matches {
			continue
		}

		plistPath := filepath.Join(dir, entry.Name())
		if a.IsAvailable() {
			a.unloadService(ctx, uid, label, plistPath)
		}
		if err := fileutil.Remove(plistPath); err != nil && !os.IsNotExist(err) {
			logging.LogSwallowedError(err)
		}
		cleaned = append(cleaned, label)
	}

	return cleaned, nil
}
