package overseer

import (
	"context"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/observability"
)

const (
	defaultHealthMaxErrors = 3
	defaultHealthTimeout   = 15 * time.Second
	overseerComponentName  = "overseer"
)

type runningHealthCandidate struct {
	name   string
	pid    int
	gen    uint64
	exited chan struct{}
}

// HealthMonitor returns the supervisor's live daemon health monitor.
func (s *Supervisor) HealthMonitor() *HealthMonitor {
	return s.healthMonitor
}

// RegisterHealthProbe registers an active health probe for a managed daemon.
func (s *Supervisor) RegisterHealthProbe(name string, probe DaemonHealthCheck) {
	if s == nil || s.healthMonitor == nil || name == "" {
		return
	}
	s.healthMonitor.RegisterProbe(name, probe)
}

func (s *Supervisor) collectRunningHealthCandidatesLocked() []runningHealthCandidate {
	candidates := make([]runningHealthCandidate, 0, len(s.processes))
	for name, proc := range s.processes {
		if proc == nil || isChannelClosed(proc.exited) {
			continue
		}
		status, ok := s.statuses[name]
		if !ok || status.ActualState != ActualStateRunning {
			continue
		}
		pid := proc.pid
		if pid <= 0 && proc.cmd != nil && proc.cmd.Process != nil {
			pid = proc.cmd.Process.Pid
		}
		candidates = append(candidates, runningHealthCandidate{
			name:   name,
			pid:    pid,
			gen:    proc.gen,
			exited: proc.exited,
		})
	}
	return candidates
}

// evaluateRunningHealth runs heartbeat updates and active probes strictly outside
// s.mu so slow or failing probes never block GetStatus, GetAllStatuses, or exit
// monitors, then applies updated HealthState and HealthFailureCount under s.mu
// after re-verifying daemon liveness and process generation.
func (s *Supervisor) evaluateRunningHealth(ctx context.Context, candidates []runningHealthCandidate) {
	if s == nil || s.healthMonitor == nil || len(candidates) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for _, cand := range candidates {
		if ctx.Err() != nil {
			return
		}
		if isChannelClosed(cand.exited) {
			continue
		}
		if cand.pid > 0 {
			procState, probeErr := ProbeProcess(cand.pid)
			if procState == ProcessStateDead {
				continue
			}
			if probeErr != nil && procState != ProcessStateUnverifiable {
				logging.LogSwallowedError(probeErr)
			}
		}

		if s.healthMonitor.HasProbe(cand.name) {
			s.healthMonitor.touchHeartbeat(cand.name)
		} else {
			s.healthMonitor.RecordHeartbeat(cand.name)
		}

		checkStart := time.Now()
		state, checkErr := s.healthMonitor.CheckHealth(ctx, cand.name)
		checkDur := time.Since(checkStart)
		failCount := s.healthMonitor.FailureCount(cand.name)

		recordOverseerTelemetry("daemon_health_check", cand.name, checkDur, checkErr, map[string]any{
			"pid":           cand.pid,
			"health_state":  string(state),
			"failure_count": failCount,
		})

		s.mu.Lock()
		proc, tracked := s.processes[cand.name]
		status, exists := s.statuses[cand.name]
		if tracked && exists && proc != nil && proc.gen == cand.gen &&
			!isChannelClosed(proc.exited) && status.ActualState == ActualStateRunning {
			if status.HealthState != state || status.HealthFailureCount != failCount {
				s.healthDirty = true
			}
			status.HealthState = state
			status.HealthFailureCount = failCount
		}
		s.mu.Unlock()
	}
}

func recordOverseerTelemetry(operation, daemonName string, duration time.Duration, err error, fields map[string]any) {
	rec := observability.GetDefaultRecorder(overseerComponentName)
	if rec == nil || !rec.IsEnabled() {
		return
	}
	builder := observability.NewBuilder(operation).
		WithField("daemon", daemonName).
		WithTags(overseerComponentName, "daemon", operation)
	if duration > 0 {
		builder = builder.WithDuration(duration)
	}
	for k, v := range fields {
		builder = builder.WithField(k, v)
	}
	if err != nil {
		builder = builder.WithError(err)
	}
	if recErr := rec.Record(operation, builder); recErr != nil {
		logging.LogSwallowedError(recErr)
	}
}
