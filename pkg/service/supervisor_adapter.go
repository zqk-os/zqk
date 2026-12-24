package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SupervisorAdapter manages services directly as child processes (suitable for containers/CI/tests).
type SupervisorAdapter struct {
	mu        sync.RWMutex
	specs     map[string]ServiceSpec
	processes map[string]*supervisedProc
}

type supervisedProc struct {
	pid       int
	process   *os.Process
	startedAt time.Time
	cancel    context.CancelFunc
	done      chan struct{}
}

// NewSupervisorAdapter creates a process-group based supervisor adapter.
func NewSupervisorAdapter() *SupervisorAdapter {
	return &SupervisorAdapter{
		specs:     make(map[string]ServiceSpec),
		processes: make(map[string]*supervisedProc),
	}
}

func (s *SupervisorAdapter) Name() string {
	return "supervisor"
}

func (s *SupervisorAdapter) IsAvailable() bool {
	return true
}

func (s *SupervisorAdapter) registerSpec(spec ServiceSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}

	s.mu.Lock()
	_, exists := s.specs[spec.ID]
	if !exists {
		s.specs[spec.ID] = spec
	}
	s.mu.Unlock()

	if exists {
		return fmt.Errorf("%w: %s", ErrServiceAlreadyExists, spec.ID)
	}
	return nil
}

func (s *SupervisorAdapter) Install(ctx context.Context, spec ServiceSpec) error {
	if err := s.registerSpec(spec); err != nil {
		return err
	}

	if spec.RunAtLoad {
		goroutinelabels.NewGoroutine("supervisor_run_at_load", "starting service on load").
			AsControlPlane().
			StartSimple(func() {
				if err := s.Start(context.Background(), spec.ID); err != nil {
					logging.LogSwallowedError(err)
				}
			})
	}

	return nil
}

func (s *SupervisorAdapter) Uninstall(ctx context.Context, id string) error {
	if err := s.Stop(ctx, id); err != nil {
		logging.LogSwallowedError(err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.specs[id]; !exists {
		return fmt.Errorf("%w: %s", ErrServiceNotFound, id)
	}

	delete(s.specs, id)
	return nil
}

func (s *SupervisorAdapter) Start(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startLocked(id)
}

func (s *SupervisorAdapter) startLocked(id string) error {
	spec, exists := s.specs[id]
	if !exists {
		return fmt.Errorf("%w: %s", ErrServiceNotFound, id)
	}

	if proc, ok := s.processes[id]; ok {
		select {
		case <-proc.done:
			delete(s.processes, id)
		default:
			return fmt.Errorf("%w: %s", ErrServiceAlreadyActive, id)
		}
	}

	cmdCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(cmdCtx, spec.Executable, spec.Arguments...) //nolint:gosec // G204: subprocess arguments come from configured service or verification commands and run without a shell

	if spec.WorkingDir != "" {
		cmd.Dir = spec.WorkingDir
	}

	if len(spec.Environment) > 0 {
		env := os.Environ()
		for k, v := range spec.Environment {
			env = append(env, fmt.Sprintf("%s=%s", k, v))
		}
		cmd.Env = env
	}

	if spec.StandardOutPath != "" {
		if f, err := fileutil.OpenFile(spec.StandardOutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, paths.FilePerm644); err == nil {
			cmd.Stdout = f
		}
	}
	if spec.StandardErrorPath != "" {
		if f, err := fileutil.OpenFile(spec.StandardErrorPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, paths.FilePerm644); err == nil {
			cmd.Stderr = f
		}
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("spawn process for %s: %w", id, err)
	}

	proc := &supervisedProc{
		pid:       cmd.Process.Pid,
		process:   cmd.Process,
		startedAt: time.Now(),
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	s.processes[id] = proc

	goroutinelabels.NewGoroutine("supervisor_proc_wait", "monitoring supervised process exit").
		AsControlPlane().
		StartSimple(func() {
			if err := cmd.Wait(); err != nil {
				logging.LogSwallowedError(err)
			}
			close(proc.done)
			s.mu.Lock()
			defer s.mu.Unlock()
			if current, ok := s.processes[id]; ok && current == proc {
				delete(s.processes, id)
			}
		})

	return nil
}

func (s *SupervisorAdapter) Stop(ctx context.Context, id string) error {
	s.mu.Lock()
	proc, ok := s.processes[id]
	if !ok {
		_, specExists := s.specs[id]
		s.mu.Unlock()
		if !specExists {
			return fmt.Errorf("%w: %s", ErrServiceNotFound, id)
		}
		return fmt.Errorf("%w: %s", ErrServiceNotRunning, id)
	}

	delete(s.processes, id)
	s.mu.Unlock()

	proc.cancel()
	if proc.process != nil {
		if err := proc.process.Signal(syscall.SIGTERM); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return nil
}

func (s *SupervisorAdapter) Restart(ctx context.Context, id string) error {
	if err := s.Stop(ctx, id); err != nil {
		logging.LogSwallowedError(err)
	}
	return s.Start(ctx, id)
}

func (s *SupervisorAdapter) Status(ctx context.Context, id string) (ServiceStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := ServiceStatus{
		ID:    id,
		State: StateStopped,
	}

	if _, exists := s.specs[id]; !exists {
		return st, nil
	}

	proc, ok := s.processes[id]
	if !ok {
		return st, nil
	}

	select {
	case <-proc.done:
		return st, nil
	default:
	}

	st.State = StateRunning
	st.PID = proc.pid
	st.Uptime = time.Since(proc.startedAt)

	return st, nil
}

func (s *SupervisorAdapter) CleanupLegacy(ctx context.Context, legacyIDs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var cleaned []string
	for _, id := range legacyIDs {
		if _, exists := s.specs[id]; exists {
			if proc, ok := s.processes[id]; ok && proc.cancel != nil {
				proc.cancel()
				delete(s.processes, id)
			}
			delete(s.specs, id)
			cleaned = append(cleaned, id)
		}
	}
	return cleaned, nil
}
