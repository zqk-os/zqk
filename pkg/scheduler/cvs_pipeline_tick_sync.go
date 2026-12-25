package scheduler

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// SyncCVSPipelineTickJobOnLifecycle updates SCH-cvs-pipeline-tick's CONVERGENCE_SESSION_ID when:
//   - The job pointed at a convergence_session that just reached a terminal status → repoint to the best
//     matching active session (see PIPELINE_TICK_TITLE_SUBSTRING).
//   - A convergence_session becomes active while the job still targets a terminal session → repoint to this
//     session when its title matches the optional substring.
//
// Best-effort: returns nil always so storage lifecycle commits are never rolled back.
func SyncCVSPipelineTickJobOnLifecycle(ctx context.Context, storage storagepkg.ObjectStorageProvider, fromState, toState string, sessionObj map[string]any) error {
	if storage == nil || len(sessionObj) == 0 {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	job, err := storage.Read(ctx, secCtx, CVSPipelineTickJobID)
	if err != nil || job == nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if FieldAsString(job[objects.FieldKeyJobType]) != JobTypeConvergenceSessionTick {
		return nil
	}
	env, ok := job[objects.FieldKeyEnvironmentVariables].(map[string]any)
	if !ok || len(env) == 0 {
		return nil
	}
	if !pipelineTickAutoRepointEnabled(env) {
		return nil
	}

	sessionID, _ := sessionObj[objects.FieldKeyID].(string)
	if sessionID == "" {
		return nil
	}
	titleSub := strings.TrimSpace(FieldAsString(env[EnvKeyPipelineTickTitleSubstring]))

	ll := objects.GetGlobalLifecycleLoader()

	switch {
	case shouldRepointOnTerminalTransition(ll, toState):
		repointPipelineTickOnTerminal(ctx, storage, secCtx, logger, env, sessionID, titleSub)
	case shouldRepointOnActivateTransition(fromState, toState):
		repointPipelineTickOnActivate(ctx, storage, secCtx, logger, env, ll, sessionObj, sessionID, titleSub)
	default:
		return nil
	}
	return nil
}

func repointPipelineTickOnTerminal(
	ctx context.Context,
	storage storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	env map[string]any,
	sessionID, titleSub string,
) {
	current := strings.TrimSpace(FieldAsString(env[EnvKeyConvergenceSessionID]))
	if current == "" || current != sessionID {
		return
	}
	replacement, ok := pickReplacementConvergenceSessionID(ctx, storage, secCtx, titleSub)
	if !ok || replacement == "" || replacement == sessionID {
		CVSPipelineTickSyncLog(logger).Info(LogEventCVSPipelineTickSyncNoReplacementActive).
			String("completed_session_id", sessionID).
			String("title_substring_filter", titleSub).
			Log()
		return
	}
	if err := updatePipelineTickConvergenceSessionID(ctx, storage, secCtx, env, replacement); err != nil {
		CVSPipelineTickSyncLog(logger).Warn(LogEventCVSPipelineTickSyncRepointAfterCompletedFailed).
			String("session_id", sessionID).
			String("replacement_session_id", replacement).
			WithError(err).
			Log()
		return
	}
	CVSPipelineTickSyncLog(logger).Info(LogEventCVSPipelineTickSyncRepointedAfterCompleted).
		String("completed_session_id", sessionID).
		String("replacement_session_id", replacement).
		Log()
}

func repointPipelineTickOnActivate(
	ctx context.Context,
	storage storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	env map[string]any,
	ll *objects.LifecycleLoader,
	sessionObj map[string]any,
	sessionID, titleSub string,
) {
	if titleSub == "" {
		return
	}
	title := FieldAsString(sessionObj[objects.FieldKeyTitle])
	if !strings.Contains(strings.ToLower(title), strings.ToLower(titleSub)) {
		return
	}
	current := strings.TrimSpace(FieldAsString(env[EnvKeyConvergenceSessionID]))
	if current == sessionID {
		return
	}
	if current == "" {
		if err := updatePipelineTickConvergenceSessionID(ctx, storage, secCtx, env, sessionID); err != nil {
			CVSPipelineTickSyncLog(logger).Warn(LogEventCVSPipelineTickSyncSetTargetOnActivateFailed).
				String("session_id", sessionID).
				WithError(err).
				Log()
			return
		}
		CVSPipelineTickSyncLog(logger).Info(LogEventCVSPipelineTickSyncSetTargetOnActivate).
			String("session_id", sessionID).
			Log()
		return
	}
	prev, err := storage.Read(ctx, secCtx, current)
	if err != nil || len(prev) == 0 {
		applyPipelineTickRepointPrior(ctx, storage, secCtx, logger, env, current, sessionID,
			LogEventCVSPipelineTickSyncRepointMissingPriorFailed,
			LogEventCVSPipelineTickSyncRepointedPriorMissing)
		return
	}
	prevStatus := FieldAsString(prev[objects.FieldKeyStatus])
	terminal, terr := ll.IsTerminalStatusForKind(objects.KindConvergenceSession, prevStatus)
	if terr != nil || !terminal {
		logging.LogSwallowedError(terr)
		return
	}
	applyPipelineTickRepointPrior(ctx, storage, secCtx, logger, env, current, sessionID,
		LogEventCVSPipelineTickSyncRepointTerminalPriorFailed,
		LogEventCVSPipelineTickSyncRepointedTerminalPrior)
}

func applyPipelineTickRepointPrior(
	ctx context.Context,
	storage storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
	env map[string]any,
	priorTarget, sessionID, failEvent, okEvent string,
) {
	if err := updatePipelineTickConvergenceSessionID(ctx, storage, secCtx, env, sessionID); err != nil {
		CVSPipelineTickSyncLog(logger).Warn(failEvent).
			String("prior_target", priorTarget).
			String("session_id", sessionID).
			WithError(err).
			Log()
		return
	}
	if okEvent == LogEventCVSPipelineTickSyncRepointedPriorMissing {
		CVSPipelineTickSyncLog(logger).Info(okEvent).
			String("replacement_session_id", sessionID).
			Log()
		return
	}
	CVSPipelineTickSyncLog(logger).Info(okEvent).
		String("prior_target", priorTarget).
		String("replacement_session_id", sessionID).
		Log()
}

func pipelineTickAutoRepointEnabled(env map[string]any) bool {
	if env == nil {
		return true
	}
	v := strings.TrimSpace(strings.ToLower(FieldAsString(env[EnvKeyPipelineTickAutoRepoint])))
	if v == "0" || v == "false" || v == "no" {
		return false
	}
	return true
}

func shouldRepointOnTerminalTransition(ll *objects.LifecycleLoader, toState string) bool {
	if ll == nil {
		return false
	}
	terminal, err := ll.IsTerminalStatusForKind(objects.KindConvergenceSession, toState)
	return err == nil && terminal
}

func shouldRepointOnActivateTransition(fromState, toState string) bool {
	if toState != objects.ObjectStatusActive {
		return false
	}
	switch fromState {
	case "draft", "paused":
		return true
	default:
		return false
	}
}

func pickReplacementConvergenceSessionID(ctx context.Context, storage storagepkg.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, titleSubstring string) (string, bool) {
	storCtx := pkgctx.GetStorageContext()
	res, err := storage.List(ctx, secCtx, storCtx, storagepkg.ListFilter{
		Kind:    objects.KindConvergenceSession,
		Filters: map[string]any{objects.FieldKeyStatus: objects.ObjectStatusActive},
		Limit:   500,
	})
	if err != nil || res == nil || len(res.Objects) == 0 {
		return "", false
	}
	candidates := filterConvergenceSessionsByTitle(res.Objects, titleSubstring)
	if len(candidates) == 0 {
		return "", false
	}
	if titleSubstring == "" && len(candidates) != 1 {
		return "", false
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return convergenceSessionUpdatedAt(candidates[i]).After(convergenceSessionUpdatedAt(candidates[j]))
	})
	id := FieldAsString(candidates[0][objects.FieldKeyID])
	return id, id != ""
}

func filterConvergenceSessionsByTitle(objs []map[string]any, titleSubstring string) []map[string]any {
	if titleSubstring == "" {
		return objs
	}
	sub := strings.ToLower(titleSubstring)
	var out []map[string]any
	for _, o := range objs {
		t := FieldAsString(o[objects.FieldKeyTitle])
		if strings.Contains(strings.ToLower(t), sub) {
			out = append(out, o)
		}
	}
	return out
}

func convergenceSessionUpdatedAt(obj map[string]any) time.Time {
	s := FieldAsString(obj[objects.FieldKeyUpdatedAt])
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func updatePipelineTickConvergenceSessionID(ctx context.Context, storage storagepkg.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, env map[string]any, newID string) error {
	allocCap := len(env)
	if allocCap < math.MaxInt {
		allocCap++
	}
	newEnv := make(map[string]any, allocCap)
	for k, v := range env {
		newEnv[k] = v
	}
	newEnv[EnvKeyConvergenceSessionID] = newID
	return storage.Update(ctx, secCtx, CVSPipelineTickJobID, map[string]any{
		objects.FieldKeyEnvironmentVariables: newEnv,
	})
}
