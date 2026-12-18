package rollback

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	opLabelRollbackApply           = "rollback apply"
	opLabelRollbackReconstruct     = "rollback reconstruct"
	opLabelRollbackReconstructRead = "rollback reconstruct read"
	opLabelRollbackReconstructApp  = "rollback reconstruct apply"
	errObjectNotFoundFmt           = "rollback reconstruct: object %s not found"
	msgCompensateUpdateFailed      = "rollback compensation: reverse update failed"
	msgPreReadSkipped              = "rollback apply: pre-read skipped"
)

type appliedStep struct {
	kind      string
	id        string
	prevState map[string]any
}

func deepCloneValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return deepCloneState(typed)
	case map[string]string:
		return maps.Clone(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = deepCloneValue(item)
		}
		return out
	case []string:
		return slices.Clone(typed)
	default:
		return v
	}
}

func deepCloneState(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = deepCloneValue(v)
	}
	return out
}

func compensateAppliedSteps(
	applyCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	provider storage.ObjectStorageProvider,
	applied []appliedStep,
	logger logging.Logger,
) []error {
	var compErrs []error
	for i := len(applied) - 1; i >= 0; i-- {
		step := applied[i]
		if err := provider.Update(applyCtx, secCtx, step.id, deepCloneState(step.prevState)); err != nil {
			if logger != nil {
				logger.Warn(msgCompensateUpdateFailed,
					logging.KindField(logging.SanitizeLogValue(step.kind)),
					logging.IDField(logging.SanitizeLogValue(step.id)),
					logging.Error(logging.SanitizeLogError(err)),
				)
			}
			compErrs = append(compErrs, errfmt.Errorf("compensate %s/%s: %w", step.kind, step.id, err))
		}
	}
	return compErrs
}

func formatBatchFailureWithCompensation(opLabel, kind, id string, cause error, compErrs []error) error {
	if len(compErrs) > 0 {
		return errfmt.Errorf("%s %s/%s (compensation failed: %v): %w", opLabel, kind, id, errors.Join(compErrs...), cause)
	}
	return errfmt.Errorf("%s %s/%s: %w", opLabel, kind, id, cause)
}

// Capture records a rollback point with the given scope and states. If config.CaptureEnabled is false, returns without error and empty ID.
// getStates is called to obtain the object states to snapshot (e.g. read from storage for status-relevant graph).
// Returns the rollback point ID. After append, Retain is not called automatically — caller should call Retain periodically or after Capture.
func Capture(projectRoot, scopeType, scopeID string, getStates func() ([]ObjectState, error)) (pointID string, err error) {
	cfg := DefaultConfig()
	if !cfg.CaptureEnabled {
		return "", nil
	}
	states, err := getStates()
	if err != nil {
		return "", errfmt.Newf("rollback capture: get states").Wrap(err)
	}
	if len(states) == 0 {
		return "", nil
	}
	store, err := NewStore(projectRoot)
	if err != nil {
		return "", err
	}
	p := &RollbackPoint{
		ID:           "rb-" + time.Now().UTC().Format("20060102-150405.000000000"),
		Timestamp:    time.Now().UTC(),
		ScopeType:    scopeType,
		ScopeID:      scopeID,
		ObjectStates: states,
	}
	if err := store.Append(p); err != nil {
		return "", err
	}
	return p.ID, nil
}

// List returns metadata for rollback points, most recent last. Optionally limit to last n and/or within duration.
func List(projectRoot string, lastN int, withinDuration time.Duration) ([]Meta, error) {
	store, err := NewStore(projectRoot)
	if err != nil {
		return nil, err
	}
	metas, err := store.List()
	if err != nil {
		return nil, err
	}
	if withinDuration > 0 {
		cutoff := time.Now().UTC().Add(-withinDuration)
		var filtered []Meta
		for _, m := range metas {
			if !m.Timestamp.Before(cutoff) {
				filtered = append(filtered, m)
			}
		}
		metas = filtered
	}
	if lastN > 0 && len(metas) > lastN {
		metas = metas[len(metas)-lastN:]
	}
	return metas, nil
}

// Get returns a rollback point by ID.
func Get(projectRoot, pointID string) (*RollbackPoint, error) {
	store, err := NewStore(projectRoot)
	if err != nil {
		return nil, err
	}
	return store.Get(pointID)
}

// Apply reapplies the object states from the rollback point to storage (quick rollback path).
// If any step in the batch fails mid-way, previously applied objects are compensated in reverse order.
func Apply(ctx context.Context, projectRoot, pointID string, provider storage.ObjectStorageProvider) error {
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	p, err := Get(projectRoot, pointID)
	if err != nil || p == nil {
		return errfmt.Errorf("rollback point not found: %s", pointID)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	// Rollback is a recovery path: bypass forward lifecycle transition edges so
	// archived or terminal objects can be restored to their historical snapshot status.
	applyCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "rollback apply restore snapshot"))
	logger := logging.NewEventLogger(ctx)
	applied := make([]appliedStep, 0, len(p.ObjectStates))
	for _, obj := range p.ObjectStates {
		var prevClone map[string]any
		if prev, readErr := provider.Read(ctx, secCtx, obj.ID); readErr == nil && prev != nil {
			prevClone = deepCloneState(prev)
		} else if readErr != nil {
			logger.LogDebug(msgPreReadSkipped,
				logging.KindField(obj.Kind),
				logging.IDField(obj.ID),
				logging.Error(readErr))
		}
		if err := provider.Update(applyCtx, secCtx, obj.ID, obj.State); err != nil {
			logger.LogDebug("rollback apply: update failed",
				logging.KindField(obj.Kind),
				logging.IDField(obj.ID),
				logging.Error(err))
			compErrs := compensateAppliedSteps(applyCtx, secCtx, provider, applied, logger.Logger())
			return formatBatchFailureWithCompensation(opLabelRollbackApply, obj.Kind, obj.ID, err, compErrs)
		}
		if prevClone != nil {
			applied = append(applied, appliedStep{
				kind:      obj.Kind,
				id:        obj.ID,
				prevState: prevClone,
			})
		}
	}
	return nil
}

// ApplyReconstruct is the beyond-threshold rollback path: for each ref, reconstruct state at
// targetTimestamp from the change journal and apply. Use when the rollback point was pruned.
// refs must be the status-relevant graph for the scope (e.g. from lifecycle.RecomputeRefsFromScope).
// If any step in the batch fails mid-way, previously applied objects are compensated in reverse order.
func ApplyReconstruct(
	ctx context.Context,
	projectRoot string,
	targetTimestamp time.Time,
	refs []ObjectRef,
	provider storage.ObjectStorageProvider,
	logger logging.Logger,
) error {
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	if logger == nil {
		logger = logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	// Rollback reconstruct is a recovery path: bypass forward lifecycle transition edges
	// so archived/terminal objects can be restored to their reconstructed historical status.
	applyCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "rollback reconstruct restore historical snapshot"))
	applied := make([]appliedStep, 0, len(refs))
	for _, ref := range refs {
		if ref.Kind == emptyValue || ref.ID == emptyValue {
			continue
		}
		current, err := provider.Read(ctx, secCtx, ref.ID)
		if err != nil {
			compErrs := compensateAppliedSteps(applyCtx, secCtx, provider, applied, logger)
			return formatBatchFailureWithCompensation(opLabelRollbackReconstructRead, ref.Kind, ref.ID, err, compErrs)
		}
		if current == nil {
			compErrs := compensateAppliedSteps(applyCtx, secCtx, provider, applied, logger)
			notFoundErr := errfmt.Errorf(errObjectNotFoundFmt, ref.ID)
			if len(compErrs) > 0 {
				return errfmt.Errorf("%s (compensation failed: %v)", notFoundErr.Error(), errors.Join(compErrs...))
			}
			return notFoundErr
		}
		prevClone := deepCloneState(current)
		reconstructed, err := storage.ReconstructStateAtTimestamp(ctx, provider, current, ref.ID, ref.Kind, targetTimestamp, logger)
		if err != nil {
			compErrs := compensateAppliedSteps(applyCtx, secCtx, provider, applied, logger)
			return formatBatchFailureWithCompensation(opLabelRollbackReconstruct, ref.Kind, ref.ID, err, compErrs)
		}
		if err := provider.Update(applyCtx, secCtx, ref.ID, reconstructed); err != nil {
			compErrs := compensateAppliedSteps(applyCtx, secCtx, provider, applied, logger)
			return formatBatchFailureWithCompensation(opLabelRollbackReconstructApp, ref.Kind, ref.ID, err, compErrs)
		}
		applied = append(applied, appliedStep{
			kind:      ref.Kind,
			id:        ref.ID,
			prevState: prevClone,
		})
	}
	return nil
}

// Retain trims the rollback store to the configured keep count and duration.
func Retain(projectRoot string) error {
	cfg := DefaultConfig()
	store, err := NewStore(projectRoot)
	if err != nil {
		return err
	}
	return store.Retain(cfg.RetainCount, cfg.RetainDuration)
}
