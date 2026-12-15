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
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const defaultAdoptGracePeriod = 3 * time.Second

// StandaloneStopper stops an unmanaged standalone process by PID with a grace period.
type StandaloneStopper func(ctx context.Context, pid int, grace time.Duration) error

// CommandExecutor represents the interface for launching subprocesses.
type CommandExecutor func(ctx context.Context, name string, args ...string) *exec.Cmd

// Supervisor runs the reconciliation loop, managing process lifecycles and crash recovery.
type Supervisor struct {
	reconcileMu             sync.Mutex
	mu                      sync.Mutex
	projectRoot             string
	registry                *Registry
	pgMgr                   *ProcessGroupManager
	statuses                map[string]*DaemonStatus
	processes               map[string]*exec.Cmd
	cmdExecutor             CommandExecutor
	customCmdExecutor       bool
	stopStandalonePID       StandaloneStopper
	customStopStandalonePID bool
	adoptGracePeriod        time.Duration
	statusWriteInterval     time.Duration
	lastStatusWrite         time.Time
	stopCh                  chan struct{}
	doneCh                  chan struct{}
	lifetimeCtx             context.Context
	lifetimeCancel          context.CancelFunc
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
		stopStandalonePID:   terminateSinglePID,
		adoptGracePeriod:    defaultAdoptGracePeriod,
		statusWriteInterval: DefaultStatusFileWriteInterval,
		stopCh:              make(chan struct{}),
		doneCh:              make(chan struct{}),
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

// SetStandaloneStopper overrides standalone process termination during adoption (primarily for testing).
func (s *Supervisor) SetStandaloneStopper(fn StandaloneStopper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopStandalonePID = fn
	s.customStopStandalonePID = fn != nil
}

// SetAdoptGracePeriod overrides the grace period used when adopting standalone daemons.
func (s *Supervisor) SetAdoptGracePeriod(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 {
		s.adoptGracePeriod = d
	}
}

func isGoTestBinary(exe string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(exe)))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func isGoTestProcess(pid int) bool {
	cmdLine := process.ProcessCommandLine(pid)
	if cmdLine == "" {
		return false
	}
	tokens := process.TokenizeCommandLine(cmdLine)
	if len(tokens) == 0 {
		return false
	}
	return isGoTestBinary(tokens[0])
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
	loopCtx := s.lifetimeCtx
	s.mu.Unlock()

	// Initial reconciliation
	if err := s.Reconcile(loopCtx); err != nil {
		return err
	}
	s.writeStatusSnapshot(true)

	goroutinelabels.NewGoroutine("overseer_supervisor_loop", "overseer periodic reconciliation and process reaping").
		StartSimple(func() {
			defer close(s.doneCh)
			ticker := time.NewTicker(pollInterval)
			defer ticker.Stop()

			for {
				select {
				case <-s.stopCh:
					return
				case <-loopCtx.Done():
					return
				case <-ticker.C:
					if err := s.Reconcile(loopCtx); err != nil {
						logging.LogSwallowedError(err)
					}
					s.pgMgr.ReapZombies()
					s.writeStatusSnapshot(false)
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

	if err := RemoveOverseerStatusFile(s.projectRoot); err != nil {
		logging.LogSwallowedError(err)
	}

	return nil
}

// writeStatusSnapshot atomically updates the project-local overseer heartbeat/status file
// so sandboxed readers can verify overseer liveness and daemon supervision without IPC or ps.
func (s *Supervisor) writeStatusSnapshot(force bool) {
	s.mu.Lock()
	projectRoot := s.projectRoot
	if strings.TrimSpace(projectRoot) == "" {
		s.mu.Unlock()
		return
	}
	interval := s.statusWriteInterval
	if interval <= 0 {
		interval = DefaultStatusFileWriteInterval
	}
	now := time.Now().UTC()
	if !force && !s.lastStatusWrite.IsZero() && now.Sub(s.lastStatusWrite) < interval {
		s.mu.Unlock()
		return
	}
	s.lastStatusWrite = now

	statuses := make([]DaemonStatus, 0, len(s.statuses))
	for _, st := range s.statuses {
		statuses = append(statuses, *st)
	}
	var pgid int
	if s.pgMgr != nil {
		pgid = s.pgMgr.PGID()
	}
	s.mu.Unlock()

	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Name < statuses[j].Name
	})

	snap := OverseerStatusSnapshot{
		OverseerPID:  os.Getpid(),
		OverseerPGID: pgid,
		ProjectRoot:  projectRoot,
		UpdatedAt:    now,
		Binary:       CurrentBinaryFingerprint(),
		Daemons:      statuses,
	}
	if err := WriteOverseerStatusFile(projectRoot, snap); err != nil {
		logging.LogSwallowedError(err)
	}
}

// Reconcile evaluates all daemon specs, adopting any standalone enabled daemons,
// starting enabled ones, and stopping disabled ones.
func (s *Supervisor) Reconcile(ctx context.Context) error {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	adoptedNames, adoptErrors := s.adoptStandaloneCandidates(ctx)

	// Reconcile desired vs actual state under supervisor lock.
	s.mu.Lock()
	select {
	case <-s.stopCh:
		s.mu.Unlock()
		return nil
	case <-ctx.Done():
		s.mu.Unlock()
		return ctx.Err()
	default:
	}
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
				if adoptErr, hasErr := adoptErrors[spec.Name]; hasErr {
					status.LastError = adoptErr.Error()
					continue
				}
				if adoptedNames[spec.Name] {
					status.BackoffUntil = time.Time{}
				}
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
				status.Supervised = false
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

// adoptStandaloneCandidates identifies enabled daemons not currently supervised
// and gracefully terminates any pre-existing project-scoped standalone instances
// outside the supervisor lock so Reconcile can launch supervised replacements.
func (s *Supervisor) adoptStandaloneCandidates(ctx context.Context) (map[string]bool, map[string]error) {
	s.mu.Lock()
	initialSpecs := s.registry.List()
	trackedPIDs := make(map[int]struct{}, len(s.processes))
	for _, cmd := range s.processes {
		if cmd != nil && cmd.Process != nil && cmd.Process.Pid > 0 {
			trackedPIDs[cmd.Process.Pid] = struct{}{}
		}
	}
	adoptionCandidates := make([]*DaemonSpec, 0, len(initialSpecs))
	for _, spec := range initialSpecs {
		if spec.DesiredState != DesiredStateEnabled {
			continue
		}
		status, exists := s.statuses[spec.Name]
		if !exists || status.ActualState != ActualStateRunning {
			adoptionCandidates = append(adoptionCandidates, spec)
		}
	}
	s.mu.Unlock()

	adoptedNames := make(map[string]bool)
	adoptErrors := make(map[string]error)
	for _, spec := range adoptionCandidates {
		adopted, err := s.adoptStandaloneDaemon(ctx, spec, trackedPIDs)
		if err != nil {
			adoptErrors[spec.Name] = err
			continue
		}
		if adopted {
			adoptedNames[spec.Name] = true
		}
	}
	return adoptedNames, adoptErrors
}

// adoptStandaloneDaemon checks whether an unmanaged process holds the project-local
// singleton lock for spec.Name and, after fail-closed ownership verification,
// gracefully terminates it and waits for the lock to be released so the supervisor
// can immediately launch a supervised replacement.
func (s *Supervisor) adoptStandaloneDaemon(ctx context.Context, spec *DaemonSpec, trackedPIDs map[int]struct{}) (bool, error) {
	if spec == nil || strings.TrimSpace(s.projectRoot) == "" || strings.TrimSpace(spec.Name) == "" {
		return false, nil
	}

	running, pid, err := singleton.IsDaemonRunning(s.projectRoot, spec.Name)
	if err != nil || !running {
		return false, nil
	}

	if pid <= 1 || pid == os.Getpid() {
		return false, errfmt.Errorf("refusing to adopt standalone daemon %s with unsafe PID %d", spec.Name, pid)
	}
	if _, isTracked := trackedPIDs[pid]; isTracked {
		return false, nil
	}

	lockPath := singleton.LockFilePath(s.projectRoot, spec.Name)
	meta, metaErr := singleton.ReadLockMetadata(lockPath)
	if metaErr != nil || meta == nil {
		return false, errfmt.Errorf("refusing to adopt standalone daemon %s (pid %d): unable to verify lock metadata", spec.Name, pid)
	}
	if strings.TrimSpace(meta.ProjectRoot) != "" {
		if singleton.IsForeignLock(meta.ProjectRoot, s.projectRoot) {
			return false, nil
		}
	} else {
		cmdLine := process.ProcessCommandLine(pid)
		if !process.CmdLineBelongsToProjectRoot(cmdLine, "", s.projectRoot) {
			return false, errfmt.Errorf("refusing to adopt standalone daemon %s (pid %d): unable to verify project root ownership", spec.Name, pid)
		}
	}

	s.mu.Lock()
	stopFn := s.stopStandalonePID
	customStop := s.customStopStandalonePID
	grace := s.adoptGracePeriod
	s.mu.Unlock()

	if !customStop && spec.Env["TEST_OVERSEER_HELPER"] == "" && isGoTestProcess(pid) {
		return false, errfmt.Errorf("refusing to terminate Go test binary (pid %d) while adopting daemon %s", pid, spec.Name)
	}

	if stopFn == nil {
		stopFn = terminateSinglePID
	}
	if grace <= 0 {
		grace = defaultAdoptGracePeriod
	}

	if err := stopFn(ctx, pid, grace); err != nil {
		return false, errfmt.Newf("stop standalone daemon %s (pid %d)", spec.Name, pid).Wrap(err)
	}

	if !waitForDaemonLockRelease(ctx, s.projectRoot, spec.Name, grace) {
		return false, errfmt.Errorf("timed out waiting for standalone daemon %s (pid %d) to release lock", spec.Name, pid)
	}

	return true, nil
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
			// Subcommand of zqk (e.g. "scheduler", "ambient", "object", "kernel", "broker")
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
	case "privileged-broker":
		daemonRole = "broker"
	default:
		if len(spec.Command) > 0 {
			switch spec.Command[0] {
			case "scheduler":
				daemonRole = "sched"
			case "ambient":
				daemonRole = "amb"
			case "broker":
				daemonRole = "broker"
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
