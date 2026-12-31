package storage

import (
	"context"
	"maps"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// DryRunMutationValidator validates Create, Update, and Delete mutations against
// storage spec, lifecycle preconditions, and reference rules without persisting to disk.
type DryRunMutationValidator interface {
	DryRunValidateCreate(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error
	DryRunValidateUpdate(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error
	DryRunValidateDelete(ctx context.Context, secCtx *SecurityContext, id string, cascade bool) error
}

type dryRunOverlayContextKey struct{}

// DryRunOverlay tracks staged objects and deletions in-memory during multi-statement
// dry-run transactions so later statements validate against earlier staged writes.
type DryRunOverlay struct {
	Objects    map[string]map[string]any
	DraftPlane map[string]bool
	Deleted    map[string]bool
}

// NewDryRunOverlay allocates an empty dry-run overlay.
func NewDryRunOverlay() *DryRunOverlay {
	return &DryRunOverlay{
		Objects:    make(map[string]map[string]any),
		DraftPlane: make(map[string]bool),
		Deleted:    make(map[string]bool),
	}
}

// WithDryRunOverlay attaches a DryRunOverlay to ctx.
func WithDryRunOverlay(ctx context.Context, overlay *DryRunOverlay) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, dryRunOverlayContextKey{}, overlay)
}

// DryRunOverlayFromContext returns the DryRunOverlay attached to ctx, if any.
func DryRunOverlayFromContext(ctx context.Context) *DryRunOverlay {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(dryRunOverlayContextKey{}).(*DryRunOverlay)
	return v
}

func cloneDryRunMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	maps.Copy(out, src)
	return out
}

func (o *DryRunOverlay) recordCreate(id string, obj map[string]any, useDraftPlane bool) {
	if o == nil || id == "" {
		return
	}
	o.Objects[id] = cloneDryRunMap(obj)
	o.DraftPlane[id] = useDraftPlane
	delete(o.Deleted, id)
}

func (o *DryRunOverlay) recordUpdate(oldID, newID string, idUpdated bool, merged map[string]any, kind string) {
	if o == nil {
		return
	}
	targetID := oldID
	if idUpdated && newID != "" {
		targetID = newID
		o.Deleted[oldID] = true
		delete(o.Objects, oldID)
	}
	o.Objects[targetID] = cloneDryRunMap(merged)
	delete(o.Deleted, targetID)
	if isDraft, ok := o.DraftPlane[oldID]; ok {
		o.DraftPlane[targetID] = isDraft
	} else {
		o.DraftPlane[targetID] = caspkg.UseObjectDraftPlane(kind, merged, false)
	}
}

func (o *DryRunOverlay) recordDelete(id string) {
	if o == nil || id == "" {
		return
	}
	o.Deleted[id] = true
	delete(o.Objects, id)
	delete(o.DraftPlane, id)
}

// DryRunValidateCreate executes all commit-time Create validation checks (kernel CAS
// policy, spec, lifecycle, references, and WAL record size) without writing to disk.
func (f *FileObjectStorage) DryRunValidateCreate(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error {
	if f.closed.Load() {
		return ErrStorageClosed
	}
	cloned := cloneDryRunMap(obj)
	kind, _ := cloned[objects.FieldKeyKind].(string)
	id, _ := cloned[objects.FieldKeyID].(string)
	status, _ := cloned[objects.FieldKeyStatus].(string)

	if overlay := DryRunOverlayFromContext(ctx); overlay != nil && id != "" {
		if _, exists := overlay.Objects[id]; exists && !overlay.Deleted[id] {
			return ErrObjectExists
		}
	}

	return kernelcas.RunCreate(ctx, nil, &kernelcas.Mutation{
		Kind:   kind,
		ID:     id,
		Status: status,
		Intent: kernelcas.IntentCreate,
		Reason: pkgctx.GetLifecycleBreakGlassReason(ctx),
		CommitFn: func(c context.Context) error {
			prepared, err := f.prepareObjectForCreateCommit(c, secCtx, cloned)
			if err != nil {
				return err
			}
			if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
				overlay.recordCreate(prepared.id, cloned, prepared.useDraftPlane)
			}
			return nil
		},
	})
}

func (f *FileObjectStorage) checkDryRunWritePreconditions() error {
	if f.closed.Load() {
		return ErrStorageClosed
	}
	if err := f.CheckTestRepoWriteGuard(); err != nil {
		return err
	}
	return nil
}

// DryRunValidateUpdate executes all commit-time Update validation checks (RBAC,
// lifecycle transition, field restrictions, spec, lifecycle preconditions, and references)
// without writing to disk.
func (f *FileObjectStorage) DryRunValidateUpdate(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error {
	if err := f.checkDryRunWritePreconditions(); err != nil {
		return err
	}
	clonedUpdates := cloneDryRunMap(updates)

	kind := ""
	if f.idValidator != nil {
		if loadErr := f.idValidator.LoadPatterns(); loadErr != nil {
			logging.LogSwallowedError(loadErr)
		}
		kind = f.idValidator.InferKindFromID(id)
	}
	intent := kernelcas.IntentUpdateFields
	if _, hasStatus := clonedUpdates[objects.FieldKeyStatus]; hasStatus {
		intent = kernelcas.IntentTransition
	}
	run := kernelcas.RunUpdate
	if intent == kernelcas.IntentTransition {
		run = kernelcas.RunTransition
	}

	return run(ctx, nil, &kernelcas.Mutation{
		Kind:   kind,
		ID:     id,
		Intent: intent,
		Reason: pkgctx.GetLifecycleBreakGlassReason(ctx),
		CommitFn: func(c context.Context) error {
			p, err := f.prepareAndMergeFileObjectUpdate(c, secCtx, id, clonedUpdates)
			if err != nil {
				return err
			}
			if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
				overlay.recordUpdate(id, p.newID, p.idUpdated, p.existing, p.kind)
			}
			return nil
		},
	})
}

// DryRunValidateDelete executes all commit-time Delete validation checks (CLI guard,
// existence, RBAC, core-kernel protection, and dependent checks) without deleting on disk.
func (f *FileObjectStorage) DryRunValidateDelete(ctx context.Context, secCtx *SecurityContext, id string, cascade bool) error {
	if err := f.checkDryRunWritePreconditions(); err != nil {
		return err
	}
	kind, err := f.authorizeDeleteAndGetKind(ctx, secCtx, id)
	if err != nil {
		return err
	}
	return kernelcas.RunErase(ctx, nil, &kernelcas.Mutation{
		Kind:       kind,
		ID:         id,
		Intent:     kernelcas.IntentEraseLogical,
		Cascade:    cascade,
		UnlinkRefs: UnlinkReferencesBeforeDelete(ctx),
		CommitFn: func(c context.Context) error {
			if _, _, err := f.validateDeletePreCommit(c, secCtx, id, cascade); err != nil {
				return err
			}
			if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
				overlay.recordDelete(id)
			}
			return nil
		},
	})
}

func (f *FileObjectStorage) readWithDryRunOverlay(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
		if overlay.Deleted[id] {
			return nil, errfmt.Errorf("%w: %s", ErrObjectNotFound, id)
		}
		if obj, ok := overlay.Objects[id]; ok {
			return cloneDryRunMap(obj), nil
		}
	}
	return f.Read(ctx, secCtx, id)
}
