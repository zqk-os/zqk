package overseer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CommandExecutor represents the interface for launching subprocesses.
type CommandExecutor func(ctx context.Context, name string, args ...string) *exec.Cmd

// Supervisor runs the reconciliation loop, managing process lifecycles and crash recovery.
type Supervisor struct {
	mu                sync.Mutex
	projectRoot       string
	registry          *Registry
	pgMgr             *ProcessGroupManager
	statuses          map[string]*DaemonStatus
	processes         map[string]*exec.Cmd
	cmdExecutor       CommandExecutor
	customCmdExecutor bool
	stopCh            chan struct{}
	doneCh            chan struct{}
	lifetimeCtx       context.Context
	lifetimeCancel    context.CancelFunc
}

// NewSupervisor instantiates a daemon supervisor.
func NewSupervisor(projectRoot string, registry *Registry, pgMgr *ProcessGroupManager) *Supervisor {
	sup := &Supervisor{
		projectRoot: projectRoot,
		registry:    registry,
		pgMgr:       pgMgr,
		statuses:    make(map[string]*DaemonStatus),
		processes:   make(map[string]*exec.Cmd),
		cmdExecutor: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, name, args...)
		},
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	sup.lifetimeCtx, sup.lifetimeCancel = context.WithCancel(context.Background())
	sup.initStatuses()
	return sup
}

// SetCommandExecutor overrides the command launcher (primarily for testing).
func (s *Supervisor) SetCommandExecutor(fn CommandExecutor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmdExecutor = fn
	s.customCmdExecutor = true
}

func isGoTestBinary(exe string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(exe)))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func (s *Supervisor) initStatuses() {
	specs := s.registry.List()
	for _, spec := range specs {
		s.statuses[spec.Name] = &DaemonStatus{
			Name:         spec.Name,
			DesiredState: spec.DesiredState,
			ActualState:  ActualStateStopped,
		}
	}
}

// Start begins background reconciliation at the specified poll interval.
func (s *Supervisor) Start(ctx context.Context, pollInterval time.Duration) error {
	if pollInterval <= 0 {
		pollInterval = 100 * time.Millisecond
	}

	s.mu.Lock()
	if s.lifetimeCancel != nil {
		s.lifetimeCancel()
	}
	s.lifetimeCtx, s.lifetimeCancel = context.WithCancel(ctx)
	s.mu.Unlock()

	// Initial reconciliation
	if err := s.Reconcile(ctx); err != nil {
		return err
	}

	goroutinelabels.NewGoroutine("overseer_supervisor_loop", "overseer periodic reconciliation and process reaping").
		StartSimple(func() {
			defer close(s.doneCh)
			ticker := time.NewTicker(pollInterval)
			defer ticker.Stop()

			for {
				select {
				case <-s.stopCh:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := s.Reconcile(ctx); err != nil {
						logging.LogSwallowedError(err)
					}
					s.pgMgr.ReapZombies()
				}
			}
		})

	return nil
}

// Stop terminates the supervisor and all managed daemons.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.lifetimeCancel != nil {
		s.lifetimeCancel()
	}
	select {
	case <-s.stopCh:
		s.mu.Unlock()
		return nil
	default:
		close(s.stopCh)
	}
	s.mu.Unlock()

	select {
	case <-s.doneCh:
	case <-ctx.Done():
		return ctx.Err()
	}

	// Snapshot running processes to terminate without holding lock during wait
	s.mu.Lock()
	pidsToKill := make([]int, 0, len(s.processes))
	for name, cmd := range s.processes {
		if cmd != nil && cmd.Process != nil {
			pidsToKill = append(pidsToKill, cmd.Process.Pid)
		}
		if status, ok := s.statuses[name]; ok {
			status.ActualState = ActualStateStopped
			status.PID = 0
			status.PGID = 0
		}
	}
	s.processes = make(map[string]*exec.Cmd)
	s.mu.Unlock()

	// Terminate process groups outside the supervisor lock
	for _, pid := range pidsToKill {
		if err := s.pgMgr.TerminateGroup(ctx, pid, 300*time.Millisecond); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return nil
}

// Reconcile evaluates all daemon specs, starting enabled ones and stopping disabled ones.
func (s *Supervisor) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	var pidsToStop []int
	specs := s.registry.List()
	now := time.Now()

	for _, spec := range specs {
		status, exists := s.statuses[spec.Name]
		if !exists {
			status = &DaemonStatus{
				Name:         spec.Name,
				DesiredState: spec.DesiredState,
				ActualState:  ActualStateStopped,
			}
			s.statuses[spec.Name] = status
		}
		status.DesiredState = spec.DesiredState

		switch spec.DesiredState {
		case DesiredStateEnabled:
			if status.ActualState != ActualStateRunning {
				// Check backoff
				if now.Before(status.BackoffUntil) {
					status.ActualState = ActualStateBackoff
					continue
				}

				// Launch daemon
				if err := s.launchDaemonLocked(ctx, spec, status); err != nil {
					status.ActualState = ActualStateCrashed
					status.LastError = err.Error()
				}
			}

		case DesiredStateDisabled:
			if status.ActualState == ActualStateRunning {
				cmd, ok := s.processes[spec.Name]
				if ok && cmd != nil && cmd.Process != nil {
					pidsToStop = append(pidsToStop, cmd.Process.Pid)
				}
				delete(s.processes, spec.Name)
				status.ActualState = ActualStateStopped
				status.PID = 0
				status.PGID = 0
			} else if status.ActualState == ActualStateBackoff {
				status.ActualState = ActualStateStopped
				status.BackoffUntil = time.Time{}
			}
		}
	}
	s.mu.Unlock()

	for _, pid := range pidsToStop {
		if err := s.pgMgr.TerminateGroup(ctx, pid, 200*time.Millisecond); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return nil
}

func (s *Supervisor) launchDaemonLocked(ctx context.Context, spec *DaemonSpec, status *DaemonStatus) error {
	if len(spec.Command) == 0 {
		return errfmt.Errorf("daemon %s has empty command", spec.Name)
	}

	exe := spec.Command[0]
	var args []string
	if len(spec.Command) > 1 {
		args = spec.Command[1:]
	}

	selfExe, err := fileutil.Executable()
	if err != nil || selfExe == "" {
		selfExe = filepath.Join(s.projectRoot, "bin", brand.ExecutableName())
	}
	selfExe = resolveDaemonRoleBinary(s.projectRoot, spec, selfExe)

	if brand.IsProductExecutable(exe) {
		exe = selfExe
	} else if !filepath.IsAbs(exe) {
		binCandidate := filepath.Join(s.projectRoot, "bin", exe)
		if fileutil.Exists(binCandidate) {
			exe = binCandidate
		} else if _, err := exec.LookPath(exe); err != nil {
			// Subcommand of zqk (e.g. "scheduler", "ambient", "object", "kernel")
			args = spec.Command
			exe = selfExe
		}
	}

	if !s.customCmdExecutor && isGoTestBinary(exe) && spec.Env["TEST_OVERSEER_HELPER"] == "" {
		return errfmt.Errorf("refusing to spawn Go test binary %q for daemon %s (fork-bomb guard)", exe, spec.Name)
	}

	spawnCtx := s.lifetimeCtx
	if spawnCtx == nil {
		spawnCtx = context.Background()
	}
	cmd := s.cmdExecutor(spawnCtx, exe, args...)
	if spec.WorkingDir != "" {
		cmd.Dir = spec.WorkingDir
	} else {
		cmd.Dir = s.projectRoot
	}

	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env,
		"ZQK_PROJECT_ROOT="+s.projectRoot,
		"ZQK_IS_DAEMON=1",
	)
	if len(spec.Env) > 0 {
		for k, v := range spec.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}

	// Capture bounded stderr tail so startup/crash failures surface actionable
	// diagnostics in daemon status instead of only "exit status 1".
	var stderrBuf *boundedTailBuffer
	if cmd.Stderr == nil {
		stderrBuf = newBoundedTailBuffer(defaultStderrTailBytes)
		cmd.Stderr = stderrBuf
	}

	// Assign child to its own dedicated process group
	s.pgMgr.PrepareCommand(cmd, true)

	if err := cmd.Start(); err != nil {
		return errfmt.Newf("spawn daemon %s", spec.Name).Wrap(err)
	}

	pid := cmd.Process.Pid
	s.pgMgr.RegisterChild(cmd)
	s.processes[spec.Name] = cmd

	fp := FingerprintExecutable(exe, BuildVersion())
	status.ActualState = ActualStateRunning
	status.PID = pid
	status.PGID = pid
	status.Supervised = true
	status.StartedAt = time.Now()
	status.LastError = ""
	status.BinaryPath = fp.Path
	status.BinaryMtime = fp.Mtime
	status.BinaryVersion = fp.Version
	status.BinarySHA256 = fp.SHA256
	status.StaleBinary = false
	status.Hint = ""

	// Launch async monitor for unexpected exit
	goroutinelabels.NewGoroutine(fmt.Sprintf("overseer_exit_mon_%s", spec.Name), fmt.Sprintf("monitor process exit for daemon %s", spec.Name)).
		StartSimple(func() {
			s.monitorProcessExit(spec.Name, cmd, spec, stderrBuf)
		})

	return nil
}

func resolveDaemonRoleBinary(projectRoot string, spec *DaemonSpec, fallbackExe string) string {
	daemonRole := ""
	switch spec.Name {
	case "scheduler":
		daemonRole = "sched"
	case "ambient", "fswatcher":
		daemonRole = "amb"
	case "privileged-writer":
		daemonRole = "pw"
	default:
		if len(spec.Command) > 0 {
			switch spec.Command[0] {
			case "scheduler":
				daemonRole = "sched"
			case "ambient":
				daemonRole = "amb"
			}
		}
	}
	if daemonRole != "" {
		if roleBin := hostservice.ResolveServiceDaemonBinary(projectRoot, daemonRole); roleBin != "" && fileutil.Exists(roleBin) {
			return roleBin
		}
	}
	return fallbackExe
}

func (s *Supervisor) monitorProcessExit(name string, cmd *exec.Cmd, spec *DaemonSpec, stderrBuf *boundedTailBuffer) {
	waitErr := cmd.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()

	// If the supervisor is shutting down, transition to stopped without backoff/restart
	select {
	case <-s.stopCh:
		if status, exists := s.statuses[name]; exists {
			status.ActualState = ActualStateStopped
			status.PID = 0
			status.PGID = 0
		}
		return
	default:
	}

	// Clean up process tracking
	delete(s.processes, name)
	if cmd.Process != nil {
		s.pgMgr.UnregisterChild(cmd.Process.Pid)
	}

	status, exists := s.statuses[name]
	if !exists {
		return
	}

	status.ExitedAt = time.Now()
	status.PID = 0
	status.PGID = 0

	// If disabled or stopping, do not restart
	if status.DesiredState == DesiredStateDisabled {
		status.ActualState = ActualStateStopped
		return
	}

	// Handle exit and exponential backoff
	status.RestartCount++
	if waitErr != nil {
		if detail := stderrBuf.TailSummary(defaultLastErrorMaxLength); detail != "" {
			status.LastError = fmt.Sprintf("%s: %s", waitErr.Error(), detail)
		} else {
			status.LastError = waitErr.Error()
		}
	}

	shift := status.RestartCount - 1
	if shift > 6 {
		shift = 6
	}
	backoff := spec.BackoffMin * time.Duration(1<<shift)
	if backoff > spec.BackoffMax {
		backoff = spec.BackoffMax
	}
	if backoff < spec.BackoffMin {
		backoff = spec.BackoffMin
	}

	status.BackoffUntil = time.Now().Add(backoff)
	status.ActualState = ActualStateBackoff
}

// Enable marks a daemon as enabled in the registry and triggers reconciliation.
func (s *Supervisor) Enable(ctx context.Context, name string) error {
	if err := s.registry.SetDesiredState(name, DesiredStateEnabled); err != nil {
		return err
	}
	return s.Reconcile(ctx)
}

// Disable marks a daemon as disabled in the registry and stops it if running.
func (s *Supervisor) Disable(ctx context.Context, name string) error {
	if err := s.registry.SetDesiredState(name, DesiredStateDisabled); err != nil {
		return err
	}
	return s.Reconcile(ctx)
}

// Restart stops and restarts a daemon.
func (s *Supervisor) Restart(ctx context.Context, name string) error {
	s.mu.Lock()
	var pidToStop int
	cmd, ok := s.processes[name]
	if ok && cmd != nil && cmd.Process != nil {
		pidToStop = cmd.Process.Pid
	}
	delete(s.processes, name)
	if status, exists := s.statuses[name]; exists {
		status.ActualState = ActualStateStopped
		status.PID = 0
		status.PGID = 0
		status.BackoffUntil = time.Time{}
	}
	s.mu.Unlock()

	if pidToStop > 0 {
		if err := s.pgMgr.TerminateGroup(ctx, pidToStop, 500*time.Millisecond); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return s.Reconcile(ctx)
}

// RestartAll stops all currently supervised daemons and triggers reconciliation
// so every enabled daemon restarts on the current binary.
func (s *Supervisor) RestartAll(ctx context.Context) error {
	s.mu.Lock()
	pidsToStop := make([]int, 0, len(s.processes))
	for name, cmd := range s.processes {
		if cmd != nil && cmd.Process != nil {
			pidsToStop = append(pidsToStop, cmd.Process.Pid)
		}
		if status, exists := s.statuses[name]; exists {
			status.ActualState = ActualStateStopped
			status.PID = 0
			status.PGID = 0
			status.Supervised = false
			status.BackoffUntil = time.Time{}
		}
	}
	s.processes = make(map[string]*exec.Cmd)
	s.mu.Unlock()

	for _, pid := range pidsToStop {
		if err := s.pgMgr.TerminateGroup(ctx, pid, 500*time.Millisecond); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return s.Reconcile(ctx)
}

// GetStatus returns the status of a single daemon, enriched with unsupervised
// singleton lock detection and binary staleness checks.
func (s *Supervisor) GetStatus(name string) (*DaemonStatus, error) {
	s.mu.Lock()
	status, ok := s.statuses[name]
	if !ok {
		s.mu.Unlock()
		return nil, errfmt.Errorf("daemon %q not found", name)
	}
	statusCopy := *status
	projectRoot := s.projectRoot
	s.mu.Unlock()

	EnrichDaemonStatus(projectRoot, &statusCopy, CurrentBinaryFingerprint())
	return &statusCopy, nil
}

// GetAllStatuses returns snapshots of all managed daemon statuses, sorted by name
// and enriched with unsupervised singleton lock detection and binary staleness checks.
func (s *Supervisor) GetAllStatuses() []DaemonStatus {
	s.mu.Lock()
	statuses := make([]DaemonStatus, 0, len(s.statuses))
	for _, status := range s.statuses {
		statuses = append(statuses, *status)
	}
	projectRoot := s.projectRoot
	s.mu.Unlock()

	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Name < statuses[j].Name
	})

	currentBin := CurrentBinaryFingerprint()
	for i := range statuses {
		EnrichDaemonStatus(projectRoot, &statuses[i], currentBin)
	}
	return statuses
}

// AddDaemon registers or updates a daemon specification and triggers reconciliation.
func (s *Supervisor) AddDaemon(ctx context.Context, spec *DaemonSpec) error {
	if spec == nil || spec.Name == "" {
		return errfmt.Errorf("daemon spec name cannot be empty")
	}
	if err := s.registry.Set(spec); err != nil {
		return err
	}
	return s.Reconcile(ctx)
}

// RemoveDaemon stops a daemon and removes it from the registry.
func (s *Supervisor) RemoveDaemon(ctx context.Context, name string) error {
	s.mu.Lock()
	var pidToStop int
	if cmd, ok := s.processes[name]; ok && cmd != nil && cmd.Process != nil {
		pidToStop = cmd.Process.Pid
	}
	delete(s.processes, name)
	delete(s.statuses, name)
	s.mu.Unlock()

	if pidToStop > 0 {
		if err := s.pgMgr.TerminateGroup(ctx, pidToStop, 200*time.Millisecond); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return s.registry.Delete(name)
}
