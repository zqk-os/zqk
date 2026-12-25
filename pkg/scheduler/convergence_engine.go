package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/convergence"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ConvergenceEngine loop interval

// ConvergenceStorageProvider defines the storage operations required by the convergence engine.
type ConvergenceStorageProvider interface {
	ListConvergenceSessions(ctx context.Context) ([]map[string]any, error)
	UpdateSessionStatus(ctx context.Context, id, status string) error
	CreatePriorityPlanForTimeout(ctx context.Context, sessionID string) error
}

const (
	convergenceEngineInterval        = 30 * time.Second
	convergenceEngineShutdownTimeout = 15 * time.Second
)

// EventKindSynthesisRequired is emitted when the Convergence Engine detects a test failure.
const EventKindSynthesisRequired = "synthesis_required"

// StartConvergenceEngine starts a background daemon that watches for active convergence_session
// objects and autonomously evaluates them using the cvs_convergence_orchestrate.sh script as a stepping stone.
func (s *Scheduler) StartConvergenceEngine(ctx context.Context) (stop func(context.Context)) {
	if s.projectRoot == emptyValue {
		SchedulerDaemonLog(s.logger).Debug("convergence_engine: skipping start, no project root").Log()
		return func(context.Context) {}
	}

	bud := goroutinelabels.DefaultBudget()
	engineBuilder := goroutinelabels.NewGoroutine("scheduler_convergence_engine", "watching for active convergence_sessions to evaluate")
	if bud != nil {
		engineBuilder = engineBuilder.WithBudget(bud)
	}

	var wg sync.WaitGroup
	wg.Add(1)

	engineBuilder.StartWithContext(ctx, func(ctx context.Context) error {
		defer wg.Done()
		ticker := time.NewTicker(convergenceEngineInterval)
		defer ticker.Stop()

		SchedulerDaemonLog(s.logger).Info("convergence_engine: started").Log()

		// Run once immediately on start
		s.evaluateActiveConvergenceSessions(ctx)
		s.evaluateStaleConvergenceSessions(ctx)

		for {
			select {
			case <-ctx.Done():
				SchedulerDaemonLog(s.logger).Info("convergence_engine: stopped").Log()
				return nil
			case <-ticker.C:
				s.evaluateActiveConvergenceSessions(ctx)
				s.evaluateStaleConvergenceSessions(ctx)
			}
		}
	})

	return func(ctx context.Context) {
		done := make(chan struct{})
		goroutinelabels.NewGoroutine("refactored_worker", "Refactored raw goroutine").
			StartSimple(func() {
				func() {
					wg.Wait()
					close(done)
				}()
			})
		shutdownTimer := time.NewTimer(convergenceEngineShutdownTimeout)
		defer shutdownTimer.Stop()

		select {
		case <-done:
		case <-ctx.Done():
			SchedulerDaemonLog(s.logger).Warn("convergence_engine: shutdown canceled by context").Log()
		case <-shutdownTimer.C:
			SchedulerDaemonLog(s.logger).Warn("convergence_engine: shutdown timed out; forcing exit").Log()
		}
	}
}

// EvaluateActiveConvergenceSessions evaluates all active convergence sessions
func (s *Scheduler) EvaluateActiveConvergenceSessions(ctx context.Context) {
	s.evaluateActiveConvergenceSessions(ctx)
}

func (s *Scheduler) prepareConvergenceStorage(ctx context.Context, warnMsg string) (*ConvergenceStorageAdapter, []map[string]any) {
	if s.storage == nil {
		return nil, nil
	}
	engineStorage := NewConvergenceStorageAdapter(s.storage)
	sessions, err := engineStorage.ListConvergenceSessions(ctx)
	if err != nil {
		SchedulerDaemonLog(s.logger).Warn(warnMsg).WithError(err).Log()
		return nil, nil
	}
	return engineStorage, sessions
}

func (s *Scheduler) extractConvergenceRollupStatus(out []byte) string {
	var result map[string]any
	if err := json.Unmarshal(out, &result); err == nil {
		if rs := objects.GetString(result, "rollup_status"); rs != "" {
			return rs
		}
	}
	rollupPath := filepath.Join(s.projectRoot, paths.ProjectDataDir, paths.LogsDir, "drift", "cvs_rollup_latest.json")
	data, err := fileutil.ReadFile(rollupPath)
	if err != nil {
		return ""
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return ""
	}
	return objects.GetString(result, "rollup_status")
}

func (s *Scheduler) handleConvergenceSynthesisRequired(ctx context.Context, engineStorage ConvergenceStorageProvider, id, rollupStatus string) {
	payload := map[string]any{
		"event_kind":              EventKindSynthesisRequired,
		objects.FieldKeySessionID: id,
		"rollup_status":           rollupStatus,
	}
	SchedulerDaemonLog(s.logger).Info("convergence_engine: emitting synthesis requirement").
		String("session_id", id).
		String("rollup_status", rollupStatus).
		Log()

	if s.samplingPipeline != nil {
		if _, err := s.samplingPipeline.Sample(payload); err != nil {
			SchedulerDaemonLog(s.logger).Debug("convergence_engine: failed to sample synthesis payload").
				String("session_id", id).
				WithError(err).
				Log()
		}
	} else {
		SchedulerDaemonLog(s.logger).Info("synthesis required").
			String("event_kind", EventKindSynthesisRequired).
			String("session_id", id).
			String("rollup_status", rollupStatus).
			Log()
	}

	updCtx := pkgctx.WithLifecycleBreakGlass(ctx, "scheduler convergence_engine")
	if err := engineStorage.UpdateSessionStatus(updCtx, id, objects.ObjectStatusPaused); err != nil {
		SchedulerDaemonLog(s.logger).Warn("convergence_engine: failed to update session status to paused").
			String("session_id", id).
			WithError(err).
			Log()
	}
}

func (s *Scheduler) evaluateSingleActiveConvergenceSession(ctx context.Context, engineStorage ConvergenceStorageProvider, id string) {
	unlock := acquireConvergenceSessionTickLock(id)
	defer unlock()

	SchedulerDaemonLog(s.logger).Debug("convergence_engine: autonomously evaluating active session").String("session_id", id).Log()

	cliBin := resolveSchedulerCLIBinary(s.projectRoot)
	cmd := s.executor.CommandContext(ctx, cliBin, "scheduler", "convergence", "measure", "--session-id", id, "--format", "json", "--skip-rollup-gates")
	env := append(os.Environ(), zqkenv.ProjectRoot().Name()+"="+s.projectRoot)
	out, runErr := executeCmdWithOutput(cmd, s.projectRoot, env)

	if runErr != nil {
		SchedulerDaemonLog(s.logger).Warn("convergence_engine: evaluation failed").
			String("session_id", id).
			WithError(runErr).
			String("output", truncateOrchestrateOutputPreview(string(out), 2000)).
			Log()
	} else {
		SchedulerDaemonLog(s.logger).Info("convergence_engine: evaluation succeeded").
			String("session_id", id).
			Log()
	}

	rollupStatus := s.extractConvergenceRollupStatus(out)
	if rollupStatus != "" && rollupStatus != "success" && rollupStatus != "ready_for_parent" {
		s.handleConvergenceSynthesisRequired(ctx, engineStorage, id, rollupStatus)
	}
}

func (s *Scheduler) evaluateActiveConvergenceSessions(ctx context.Context) {
	engineStorage, sessions := s.prepareConvergenceStorage(ctx, "convergence_engine: failed to list sessions")
	if engineStorage == nil {
		return
	}
	for _, session := range sessions {
		if err := ctx.Err(); err != nil {
			return
		}
		status, _ := session[objects.FieldKeyStatus].(string)
		if status != "active" {
			continue
		}
		id, _ := session[objects.FieldKeyID].(string)
		if id == emptyValue {
			continue
		}
		s.evaluateSingleActiveConvergenceSession(ctx, engineStorage, id)
	}
}

// EvaluateStaleConvergenceSessions evaluates all stale convergence sessions
func (s *Scheduler) EvaluateStaleConvergenceSessions(ctx context.Context) {
	s.evaluateStaleConvergenceSessions(ctx)
}

func (s *Scheduler) evaluateStaleConvergenceSessions(ctx context.Context) {
	engineStorage, sessions := s.prepareConvergenceStorage(ctx, "convergence_engine: failed to list sessions for stale evaluation")
	if engineStorage == nil {
		return
	}

	now := time.Now()
	for _, session := range sessions {
		if err := ctx.Err(); err != nil {
			return
		}

		status, _ := session[objects.FieldKeyStatus].(string)
		if !convergence.SessionStatusEligibleForAutoStaleEscalate(status) {
			continue
		}

		updatedAtStr, _ := session[objects.FieldKeyUpdatedAt].(string)
		if updatedAtStr == "" {
			continue
		}

		updatedAt, err := time.Parse(time.RFC3339, updatedAtStr)
		if err != nil {
			continue
		}

		if now.Sub(updatedAt) > time.Hour {
			id, _ := session[objects.FieldKeyID].(string)

			SchedulerDaemonLog(s.logger).Info("convergence_engine: session timed out").String("session_id", id).Log()

			// Status-only update; avoid re-saving the List payload.
			updCtx := pkgctx.WithLifecycleBreakGlass(ctx, "scheduler convergence_engine")
			if err := engineStorage.UpdateSessionStatus(updCtx, id, objects.ObjectStatusEscalated); err != nil {
				SchedulerDaemonLog(s.logger).Warn("convergence_engine: failed to update stale session status").
					String("session_id", id).
					WithError(err).
					Log()
				continue
			}

			// Create a new priority_plan at origin (grooming), then promote to active so it
			// leaves the draft plane and is List-visible (create with status=active is rewritten).
			// The origin is grooming, not planning: planning is evolution_management's origin, and
			// naming it here wrote a status the priority_plan lifecycle does not define. It
			// persisted only because the create below runs under lifecycle break-glass.
			plan := map[string]any{
				objects.FieldKeyKind:        objects.KindPriorityPlan,
				objects.FieldKeyStatus:      objects.ObjectStatusGrooming,
				objects.FieldKeyTitle:       "Drift-Control: Session " + id + " Timeout",
				objects.FieldKeyDescription: "Convergence session exceeded 1 hour timeout. Automated re-alignment required.",
			}

			createCtx := pkgctx.WithLifecycleBreakGlass(ctx, "scheduler convergence_engine")
			if err := s.storage.Create(createCtx, pkgctx.NewSystemSecurityContext(), plan); err != nil {
				SchedulerDaemonLog(s.logger).Warn("convergence_engine: failed to create priority plan for stale session").
					String("session_id", id).
					WithError(err).
					Log()
			} else if planID, _ := plan[objects.FieldKeyID].(string); planID != emptyValue {
				if err := s.storage.Update(createCtx, pkgctx.NewSystemSecurityContext(), planID, map[string]any{
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				}); err != nil {
					SchedulerDaemonLog(s.logger).Warn("convergence_engine: failed to activate priority plan for stale session").
						String("session_id", id).
						String("plan_id", planID).
						WithError(err).
						Log()
				}
			}
		}
	}
}
