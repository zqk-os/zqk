package hostservice

import (
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

// HostServiceUnit represents an individual workshop host service.
type HostServiceUnit struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Kind         string `json:"kind"`
	PID          int    `json:"pid,omitempty"`
	Running      bool   `json:"running"`
	DesiredState string `json:"desired_state"`
	Details      string `json:"details,omitempty"`
}

// RuntimeWranglerReport is the consolidated status report of all workshop host units.
type RuntimeWranglerReport struct {
	ProjectRoot string            `json:"project_root"`
	RootID      string            `json:"root_id"`
	Timestamp   time.Time         `json:"timestamp"`
	Units       []HostServiceUnit `json:"units"`
}

// RuntimeWrangler provides unified start/stop/status control across all host services for a root.
type RuntimeWrangler struct {
	AbsRoot string
}

// NewRuntimeWrangler creates a new RuntimeWrangler for the given root.
func NewRuntimeWrangler(absRoot string) *RuntimeWrangler {
	clean, err := filepath.Abs(absRoot)
	if err != nil {
		logging.LogSwallowedError(err)
		clean = absRoot
	}
	if clean == "" {
		clean = absRoot
	}
	return &RuntimeWrangler{AbsRoot: clean}
}

// Status inspects scheduler host unit, privileged-writer, MCP daemon, and mesh LaunchAgents.
func (w *RuntimeWrangler) Status() (*RuntimeWranglerReport, error) {
	rootID := RootID(w.AbsRoot)
	report := &RuntimeWranglerReport{
		ProjectRoot: w.AbsRoot,
		RootID:      rootID,
		Timestamp:   time.Now().UTC(),
		Units: []HostServiceUnit{
			w.schedulerUnitStatus(rootID),
			inspectLaunchAgentWithLegacyFallback("privileged-writer", PrivilegedWriterUnitLabel(rootID), LegacyPrivilegedWriterUnitLabel()),
			w.mcpDaemonUnitStatus(rootID),
			inspectNamedLaunchAgent("mesh-night-duty", "com.zqk.mesh.night-duty"),
			inspectNamedLaunchAgent("mesh-tpm-agy-watchdog", "com.zqk.mesh.tpm-agy-watchdog"),
		},
	}
	return report, nil
}

func (w *RuntimeWrangler) schedulerUnitStatus(rootID string) HostServiceUnit {
	unit := HostServiceUnit{
		Name:         "scheduler",
		Label:        UnitLabel(rootID),
		Kind:         "supervisor_unit",
		DesiredState: DesiredStateAbsent,
	}
	if entry, err := ResolveEntry(w.AbsRoot); err == nil {
		unit.DesiredState = entry.DesiredState
		if st, stErr := NewAdapter().Status(entry); stErr == nil {
			unit.Details = st
			if strings.Contains(strings.ToLower(st), "running") {
				unit.Running = true
			}
		}
		return unit
	}
	// Check process fallback via daemon lock / PID
	pidFile := filepath.Join(w.AbsRoot, paths.ProjectDataDir, paths.StateDir, "scheduler.pid")
	if pid, alive := readPidFile(pidFile); alive {
		unit.Running = true
		unit.PID = pid
		unit.Details = "active via pidfile"
	}
	return unit
}

func inspectNamedLaunchAgent(name, label string) HostServiceUnit {
	pid, running, details := inspectLaunchAgent(label)
	return HostServiceUnit{
		Name:         name,
		Label:        label,
		Kind:         "launch_agent",
		PID:          pid,
		Running:      running,
		DesiredState: DesiredStateEnabled,
		Details:      details,
	}
}

func inspectLaunchAgentWithLegacyFallback(name, rootLabel, legacyLabel string) HostServiceUnit {
	unit := inspectNamedLaunchAgent(name, rootLabel)
	if !unit.Running {
		if legPID, legRunning, legDetails := inspectLaunchAgent(legacyLabel); legRunning {
			unit.Label = legacyLabel
			unit.PID = legPID
			unit.Running = true
			unit.Details = legDetails + " (legacy label)"
		}
	}
	return unit
}

func (w *RuntimeWrangler) mcpDaemonUnitStatus(rootID string) HostServiceUnit {
	unit := inspectLaunchAgentWithLegacyFallback("mcp-daemon", MCPDaemonUnitLabel(rootID), LegacyMCPDaemonUnitLabel())
	if unit.Running {
		return unit
	}
	mcpPidFile := filepath.Join(w.AbsRoot, paths.ProjectDataDir, "mcp", "daemon-8443.pid")
	if pid, alive := readPidFile(mcpPidFile); alive {
		unit.Running = true
		unit.PID = pid
		unit.Details = "active via pidfile"
		return unit
	}
	conn, err := net.DialTimeout("tcp", "127.0.0.1:8443", 200*time.Millisecond)
	if err == nil {
		if closeErr := conn.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		unit.Running = true
		unit.Details = "port 8443 open (external PID)"
	} else if unit.Details == "" {
		unit.Details = "stopped"
	}
	return unit
}

func terminateAndRemovePIDFile(pidFile string) {
	if pid, alive := readPidFile(pidFile); alive {
		if err := syscallutil.SignalTerminate(pid); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	removeFileBestEffort(pidFile)
}

func setEntryDesiredStateBestEffort(rootID, state string) {
	if _, err := SetEntryDesiredState(rootID, state); err != nil {
		logging.LogSwallowedError(err)
	}
}

// Stop enforces sticky stop across all workshop services for this root.
func (w *RuntimeWrangler) Stop() error {
	rootID := RootID(w.AbsRoot)

	// 1. Scheduler service stop & disable desired state
	if entry, err := ResolveEntry(w.AbsRoot); err == nil {
		runAdapterOpBestEffort(NewAdapter().Stop, entry)
		setEntryDesiredStateBestEffort(entry.RootID, DesiredStateDisabled)
	}
	// Also stop local scheduler PID if running
	terminateAndRemovePIDFile(filepath.Join(w.AbsRoot, paths.ProjectDataDir, paths.StateDir, "scheduler.pid"))

	// 2. Stop MCP Daemon
	terminateAndRemovePIDFile(filepath.Join(w.AbsRoot, paths.ProjectDataDir, "mcp", "daemon-8443.pid"))

	// 3. Stop LaunchAgents if darwin
	if (runtime.GOOS == "darwin" || launchctlRunner != nil) && (!isHostServiceLiveDisabled() || launchctlRunner != nil) {
		home := resolveUserHomeDir()
		labels := []string{
			UnitLabel(rootID),
			PrivilegedWriterUnitLabel(rootID),
			LegacyPrivilegedWriterUnitLabel(),
			MCPDaemonUnitLabel(rootID),
			LegacyMCPDaemonUnitLabel(),
			"com.zqk.mesh.night-duty",
			"com.zqk.mesh.tpm-agy-watchdog",
		}
		for _, label := range labels {
			if strings.TrimSpace(label) == "" {
				continue
			}
			plist := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
			if fi, err := fileutil.Stat(plist); err == nil && !fi.IsDir() {
				runLaunchctlBestEffort("bootout", "gui/"+uid(), plist)
				runLaunchctlBestEffort("unload", "-w", plist)
			}
		}
	}

	return nil
}

// Start initiates all enabled workshop services for this root.
func (w *RuntimeWrangler) Start() error {
	// 1. Scheduler service start & enable desired state
	if entry, err := ResolveEntry(w.AbsRoot); err == nil {
		if err := NewAdapter().Start(entry); err != nil {
			return errfmt.Newf("start scheduler host service").Wrap(err)
		}
		setEntryDesiredStateBestEffort(entry.RootID, DesiredStateEnabled)
	}
	return nil
}

func readPidFile(path string) (int, bool) {
	pid, ok := fileutil.ReadPIDFile(path)
	if !ok {
		return 0, false
	}
	// Check alive
	err := syscallutil.SignalExists(pid)
	return pid, err == nil
}

func inspectLaunchAgent(label string) (int, bool, string) {
	if runtime.GOOS != "darwin" && launchctlRunner == nil {
		return 0, false, "unsupported OS"
	}
	out, err := launchctlOutput("list")
	if err != nil {
		return 0, false, "launchctl error"
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, label) {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				pidStr := parts[0]
				statusStr := parts[1]
				if pidStr != "-" {
					if pid, err := strconv.Atoi(pidStr); err == nil {
						return pid, true, fmt.Sprintf("running (last_exit=%s)", statusStr)
					}
				}
				return 0, false, fmt.Sprintf("loaded (last_exit=%s)", statusStr)
			}
			return 0, false, "loaded"
		}
	}
	return 0, false, "not loaded"
}

// FormatReportJSON converts report to JSON bytes.
func FormatReportJSON(r *RuntimeWranglerReport) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}
