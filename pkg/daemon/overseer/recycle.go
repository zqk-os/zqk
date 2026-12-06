package overseer

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultRecycleGracePeriod = 3 * time.Second
	defaultRecycleStartWait   = 3 * time.Second
	recyclePollInterval       = 50 * time.Millisecond

	// MCPReconnectGuidance reminds operators to reconnect persistent MCP client sessions after binary upgrades.
	MCPReconnectGuidance = "If your IDE or host client maintains a persistent 'zqk mcp serve' session, reconnect or reload the MCP server so it picks up the upgraded binary."
)

// RecycleOptions controls project-scoped daemon recycling onto the current binary.
type RecycleOptions struct {
	ProjectRoot   string
	BinaryPath    string
	StopOnly      bool
	GracePeriod   time.Duration
	StartTimeout  time.Duration
	StopPID       func(ctx context.Context, pid int, grace time.Duration) error
	StartOverseer func(ctx context.Context, projectRoot, binaryPath string) (int, error)
}

// RecycleResult summarizes the outcome of RecycleProjectDaemons.
type RecycleResult struct {
	ProjectRoot      string            `json:"project_root"`
	StoppedDaemons   []string          `json:"stopped_daemons"`
	OverseerStarted  bool              `json:"overseer_started"`
	OverseerPID      int               `json:"overseer_pid,omitempty"`
	Binary           BinaryFingerprint `json:"binary"`
	Daemons          []DaemonStatus    `json:"daemons,omitempty"`
	MCPReconnectNote string            `json:"mcp_reconnect_note,omitempty"`
}

// RecycleProjectDaemons gracefully stops any running overseer and standalone/unsupervised
// daemons strictly scoped to opts.ProjectRoot, then starts the overseer on the current binary.
func RecycleProjectDaemons(ctx context.Context, opts RecycleOptions) (*RecycleResult, error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return nil, errfmt.Errorf("project root is required for daemon recycle")
	}
	projectRoot = filepath.Clean(projectRoot)
	if abs, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = abs
	}

	grace := opts.GracePeriod
	if grace <= 0 {
		grace = defaultRecycleGracePeriod
	}
	startTimeout := opts.StartTimeout
	if startTimeout <= 0 {
		startTimeout = defaultRecycleStartWait
	}

	var currentBin BinaryFingerprint
	if strings.TrimSpace(opts.BinaryPath) != "" {
		currentBin = FingerprintExecutable(opts.BinaryPath, BuildVersion())
	} else {
		currentBin = CurrentBinaryFingerprint()
	}

	stopPIDFn := opts.StopPID
	if stopPIDFn == nil {
		stopPIDFn = terminateSinglePID
	}
	startOverseerFn := opts.StartOverseer
	customStarter := startOverseerFn != nil
	if startOverseerFn == nil {
		startOverseerFn = startDetachedOverseer
	}

	result := &RecycleResult{
		ProjectRoot:      projectRoot,
		StoppedDaemons:   make([]string, 0),
		Binary:           currentBin,
		MCPReconnectNote: MCPReconnectGuidance,
	}

	selfPID := os.Getpid()
	client := NewIPCClient(SocketPath(projectRoot))

	// 1. Gracefully stop running project-scoped overseer first so it stops its managed children.
	overseerRunning, overseerPID, _ := singleton.IsDaemonRunning(projectRoot, "overseer")
	if client.IsRunning() {
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = client.Send(reqCtx, IPCRequest{Action: "shutdown"})
		cancel()
		if !waitForDaemonLockRelease(ctx, projectRoot, "overseer", grace) && overseerPID > 1 && overseerPID != selfPID {
			_ = stopPIDFn(ctx, overseerPID, grace)
			_ = waitForDaemonLockRelease(ctx, projectRoot, "overseer", grace)
		}
		result.StoppedDaemons = append(result.StoppedDaemons, "overseer")
	} else if overseerRunning && overseerPID > 1 && overseerPID != selfPID {
		_ = stopPIDFn(ctx, overseerPID, grace)
		_ = waitForDaemonLockRelease(ctx, projectRoot, "overseer", grace)
		result.StoppedDaemons = append(result.StoppedDaemons, "overseer")
	}

	// 2. Stop any remaining standalone/unsupervised daemons holding project-local singleton locks.
	activePIDs, err := singleton.ActiveDaemonPIDs(projectRoot)
	if err == nil && len(activePIDs) > 0 {
		names := make([]string, 0, len(activePIDs))
		for name := range activePIDs {
			names = append(names, name)
		}
		sort.Strings(names)

		for _, name := range names {
			pid := activePIDs[name]
			if pid <= 1 || pid == selfPID {
				continue
			}
			_ = stopPIDFn(ctx, pid, grace)
			_ = waitForDaemonLockRelease(ctx, projectRoot, name, grace)
			if !containsString(result.StoppedDaemons, name) {
				result.StoppedDaemons = append(result.StoppedDaemons, name)
			}
		}
	}

	if opts.StopOnly {
		return result, nil
	}

	if currentBin.Path == "" {
		return nil, errfmt.Errorf("cannot start overseer: unable to resolve current executable path")
	}

	// 3. Start the overseer on the current binary.
	pid, err := startOverseerFn(ctx, projectRoot, currentBin.Path)
	if err != nil {
		return result, errfmt.Newf("start overseer for %s", projectRoot).Wrap(err)
	}
	result.OverseerStarted = true
	result.OverseerPID = pid

	// When using the real detached starter, wait briefly for the IPC socket so we can return live status.
	if !customStarter {
		deadline := time.Now().Add(startTimeout)
		for time.Now().Before(deadline) {
			if client.IsRunning() {
				reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				resp, sendErr := client.Send(reqCtx, IPCRequest{Action: "status"})
				cancel()
				if sendErr == nil && resp != nil && resp.Success {
					for i := range resp.Daemons {
						EnrichDaemonStatus(projectRoot, &resp.Daemons[i], currentBin)
					}
					result.Daemons = resp.Daemons
				}
				break
			}
			pollTimer := time.NewTimer(recyclePollInterval)
			select {
			case <-ctx.Done():
				pollTimer.Stop()
				return result, nil
			case <-pollTimer.C:
			}
		}
	}

	return result, nil
}

func waitForDaemonLockRelease(ctx context.Context, projectRoot, daemonName string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		running, _, err := singleton.IsDaemonRunning(projectRoot, daemonName)
		if err != nil || !running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		pollTimer := time.NewTimer(recyclePollInterval)
		select {
		case <-ctx.Done():
			pollTimer.Stop()
			return false
		case <-pollTimer.C:
		}
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func openOverseerLogFile(projectRoot string) (*fileutil.File, error) {
	logsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		return nil, err
	}
	logPath := filepath.Join(logsDir, "overseer.log")
	return fileutil.OpenFile(logPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm644)
}

func startDetachedOverseer(_ context.Context, projectRoot, binaryPath string) (int, error) {
	devNull, err := fileutil.Open(os.DevNull)
	if err != nil {
		return 0, errfmt.Newf("open %s", os.DevNull).Wrap(err)
	}
	defer func() { _ = devNull.Close() }()

	logFile, err := openOverseerLogFile(projectRoot)
	if err != nil {
		logFile = devNull
	} else {
		defer func() { _ = logFile.Close() }()
	}

	env := append(os.Environ(),
		"ZQK_PROJECT_ROOT="+projectRoot,
		"ZQK_IS_DAEMON=1",
	)
	attr := &os.ProcAttr{
		Dir:   projectRoot,
		Env:   env,
		Files: []*os.File{devNull, logFile, logFile},
		Sys:   detachedSysProcAttr(),
	}

	proc, err := os.StartProcess(binaryPath, []string{binaryPath, "daemon", "run"}, attr)
	if err != nil {
		return 0, errfmt.Newf("spawn detached overseer %s", binaryPath).Wrap(err)
	}
	pid := proc.Pid
	_ = proc.Release()
	return pid, nil
}
