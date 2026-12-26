package storage

import (
	"context"
	"math"
	"reflect"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func (f *FileObjectStorage) mergeFileObjectUpdate(p *fileObjectUpdatePrep) error {
	existing, updates := p.existing, p.updates
	kind, id := p.kind, p.id
	ctx, secCtx := p.ctx, p.secCtx
	previousStateForJournal := p.previousStateForJournal

	mergeUpdateFieldsIntoExisting(p)
	existing[objects.FieldKeyKind] = kind

	f.preserveAndEnsureUpdateMetadata(ctx, secCtx, existing, updates, previousStateForJournal, kind, id, p.isBuiltIn, p.hasAdminRole)
	syncBacklogPriorityPairOnUpdate(kind, existing, updates)
	crud.NormalizeObjectValues(existing, kind)

	oldState, _ := previousStateForJournal[objects.FieldKeyStatus].(string)
	newState, _ := existing[objects.FieldKeyStatus].(string)
	if newState == emptyValue {
		newState, _ = updates[objects.FieldKeyStatus].(string)
	}
	applyCompleteTransitionDefaults(kind, existing, oldState, newState)

	if err := f.validateAndDispatchUpdateState(ctx, secCtx, existing, updates, previousStateForJournal, p.spec, kind, id, oldState); err != nil {
		return err
	}

	effectiveUpdates := effectiveUpdateFieldsForClassification(previousStateForJournal, existing, updates)
	runtimeDeltaOnly := !p.idUpdated && updateIsRuntimeDeltaOnly(f.projectRoot, kind, effectiveUpdates)
	mutationClass := classifyUpdateMutation(p.idUpdated, runtimeDeltaOnly)
	RecordUpdateMutationClass(kind, mutationClass)
	StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Debug(LogEventStorageObjectUpdateMutationClassifiedDebug).
		ObjectID(id).
		Kind(kind).
		String(FieldKeyMutationClass, mutationClass).
		Int(FieldKeyRequestedFields, len(updates)).
		Int(FieldKeyEffectiveFields, len(effectiveUpdates)).
		Log()

	p.oldState = oldState
	p.newState = newState
	p.effectiveUpdates = effectiveUpdates
	p.runtimeDeltaOnly = runtimeDeltaOnly
	p.existing = existing
	p.updates = updates
	return nil
}

func mergeUpdateFieldsIntoExisting(p *fileObjectUpdatePrep) {
	for k, v := range p.updates {
		if IsFieldUnset(v) {
			delete(p.existing, k)
			continue
		}
		if k == objects.FieldKeyID {
			if p.idUpdated {
				p.existing[k] = v
			}
			continue
		}
		if k == objects.FieldKeyKind {
			continue
		}
		fieldType, lifecycleMode := extractSpecFieldLifecycleRules(p.spec, k)
		if isImmutableUpdateField(k, lifecycleMode) {
			if (p.isBuiltIn && p.hasAdminRole) || pkgctx.IsLifecycleBreakGlass(p.ctx) {
				p.existing[k] = v
			}
			continue
		}
		if isAppendOnlyUpdateField(p.kind, k, fieldType, lifecycleMode) {
			if merged, ok := mergeAppendOnlyUpdateSlice(p.existing[k], v); ok {
				p.existing[k] = merged
				continue
			}
		}
		if mergeMapPatchIntoExisting(p.existing, k, v) {
			continue
		}
		p.existing[k] = v
	}
}

func extractSpecFieldLifecycleRules(spec *objects.Spec, fieldKey string) (fieldType, lifecycleMode string) {
	if spec == nil || spec.ResolvedFields == nil {
		return "", ""
	}
	fieldDefAny, ok := spec.ResolvedFields[fieldKey]
	if !ok {
		return "", ""
	}
	fieldDef, ok := fieldDefAny.(map[string]any)
	if !ok {
		return "", ""
	}
	if ft, ok := fieldDef["type"].(string); ok {
		fieldType = strings.ToLower(strings.TrimSpace(ft))
	}
	checklist, ok := fieldDef["checklist"].(map[string]any)
	if !ok {
		return fieldType, ""
	}
	lifecycleAny, exists := checklist[objects.FieldKeyOriginLifecycle]
	if !exists {
		lifecycleAny = checklist["lifecycle"]
	}
	if lifecycleStr, ok := lifecycleAny.(string); ok {
		lifecycleMode = strings.ToLower(lifecycleStr)
	}
	return fieldType, lifecycleMode
}

func isImmutableUpdateField(k, lifecycleMode string) bool {
	if k == objects.FieldKeyCreatedAt || k == objects.FieldKeyCreatedBy || k == objects.FieldKeyProvenance {
		return true
	}
	if strings.HasPrefix(lifecycleMode, "immutable") || strings.HasPrefix(lifecycleMode, "read-only") {
		return true
	}
	return lifecycleMode == "" && (k == "cas_address" || k == "hash" || k == objects.FieldKeyUpdatedAt || k == objects.FieldKeyUpdatedBy)
}

func isAppendOnlyUpdateField(kind, k, fieldType, lifecycleMode string) bool {
	isArrayField := fieldType == "" || fieldType == "list" || fieldType == "array"
	if isArrayField && (strings.HasPrefix(lifecycleMode, "append-only") || strings.HasPrefix(lifecycleMode, "append-mostly")) {
		return true
	}
	return k == objects.FieldKeyActivityLog && kind == objects.KindConvergenceSession
}

func toUpdateAnySlice(v any) []any {
	switch typed := v.(type) {
	case []any:
		return typed
	case []string:
		out := make([]any, len(typed))
		for i, s := range typed {
			out[i] = s
		}
		return out
	default:
		rv := reflect.ValueOf(v)
		if rv.IsValid() && rv.Kind() == reflect.Slice {
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = rv.Index(i).Interface()
			}
			return out
		}
		return []any{v}
	}
}

func appendUpdateAnySlice(existingVal any, newEntries []any) []any {
	switch typed := existingVal.(type) {
	case []any:
		allocCap := len(typed)
		if allocCap <= math.MaxInt-len(newEntries) {
			allocCap += len(newEntries)
		}
		merged := make([]any, 0, allocCap)
		merged = append(merged, typed...)
		return append(merged, newEntries...)
	case []string:
		allocCap := len(typed)
		if allocCap <= math.MaxInt-len(newEntries) {
			allocCap += len(newEntries)
		}
		merged := make([]any, 0, allocCap)
		for _, s := range typed {
			merged = append(merged, s)
		}
		return append(merged, newEntries...)
	default:
		return newEntries
	}
}

func mergeAppendOnlyUpdateSlice(existingVal, v any) ([]any, bool) {
	newEntries := toUpdateAnySlice(v)
	if len(newEntries) == 0 {
		return nil, false
	}
	return appendUpdateAnySlice(existingVal, newEntries), true
}

func (f *FileObjectStorage) preserveAndEnsureUpdateMetadata(ctx context.Context, secCtx *pkgctx.SecurityContext, existing, updates, previousStateForJournal map[string]any, kind, id string, isBuiltIn, hasAdminRole bool) {
	if hasNonEmptyMetadataValue(previousStateForJournal, objects.FieldKeyCreatedAt) {
		_, explicitOverride := updates[objects.FieldKeyCreatedAt]
		if !explicitOverride || ((!isBuiltIn || !hasAdminRole) && !pkgctx.IsLifecycleBreakGlass(ctx)) {
			existing[objects.FieldKeyCreatedAt] = previousStateForJournal[objects.FieldKeyCreatedAt]
		}
	}

	newStateCandidate, _ := existing[objects.FieldKeyStatus].(string)
	isLeavingDraftPlane := f.objectDraftPlaneExists(kind, id) && !shouldUseObjectDraftPlane(kind, newStateCandidate)
	if isLeavingDraftPlane || !hasNonEmptyMetadataValue(existing, objects.FieldKeyCreatedAt) {
		if !hasNonEmptyMetadataValue(existing, objects.FieldKeyCreatedAt) {
			existing[objects.FieldKeyCreatedAt] = zqktime.NowRFC3339UTC()
		}
		if !hasNonEmptyMetadataValue(existing, objects.FieldKeyCreatedBy) {
			existing[objects.FieldKeyCreatedBy] = pkgctx.ActorIDForAttribution(secCtx.AccountID)
		}
	}
	f.ensureObjectMetadata(ctx, existing, secCtx, false)
	if pkgctx.HasLifecycleBreakGlass(ctx) {
		if explicitUpdatedAt, has := updates[objects.FieldKeyUpdatedAt]; has {
			existing[objects.FieldKeyUpdatedAt] = explicitUpdatedAt
		}
		if explicitUpdatedBy, has := updates[objects.FieldKeyUpdatedBy]; has {
			existing[objects.FieldKeyUpdatedBy] = explicitUpdatedBy
		}
	}
}

func syncBacklogPriorityPairOnUpdate(kind string, existing, updates map[string]any) {
	if kind != objects.KindBacklogItem {
		return
	}
	_, updatedPri := updates[objects.FieldKeyPriority]
	_, updatedTier := updates[objects.FieldKeyPriorityTier]
	if updatedPri && !updatedTier {
		if tier, ok := objects.PriorityToTier(objects.GetString(existing, objects.FieldKeyPriority)); ok {
			existing[objects.FieldKeyPriorityTier] = tier
		}
		return
	}
	if updatedTier && !updatedPri {
		if pri, ok := objects.TierToPriority(objects.GetString(existing, objects.FieldKeyPriorityTier)); ok {
			existing[objects.FieldKeyPriority] = pri
		}
	}
}

func (f *FileObjectStorage) validateAndDispatchUpdateState(ctx context.Context, secCtx *pkgctx.SecurityContext, existing, updates, previousStateForJournal map[string]any, spec *objects.Spec, kind, id, oldState string) error {
	if kind == objects.KindWorkstream {
		workflowValidator := NewWorkflowConstraintValidator(f)
		if err := workflowValidator.ValidateWorkstreamOperation(ctx, secCtx, id, OpUpdate, kind); err != nil {
			return errfmt.Newf(ErrMsgWorkflowConstraintFail).Wrap(err)
		}
	}
	if StreamStorageEnabledForKind(kind) {
		stripStreamChainEnvelopeFields(existing, previousStateForJournal, updates, spec)
	}
	validateCtx := ctx
	if len(updates) > 0 {
		modKeys := make([]string, 0, len(updates))
		for k := range updates {
			modKeys = append(modKeys, k)
		}
		validateCtx = pkgctx.WithModifiedFields(validateCtx, modKeys)
	}
	if err := f.validateObject(validateCtx, existing, kind, oldState); err != nil {
		return errfmt.Newf(ErrMsgValidationFailed).Wrap(err)
	}
	if err := f.dispatchStatusGateway(ctx, secCtx, existing, kind, oldState); err != nil {
		return err
	}
	return nil
}

// stripStreamChainEnvelopeFields removes transport-level stream chain envelope
// fields (entry_hash, prev_hash, signer) from stream-backed records before
// strict schema validation and stream_current persistence, preserving any key
// that is either declared in the kind spec or explicitly supplied in updates.
func stripStreamChainEnvelopeFields(existing, previous, updates map[string]any, spec *objects.Spec) {
	envelopeKeys := [...]string{StreamFieldEntryHash, StreamFieldPrevHash, StreamFieldSigner}
	for _, key := range envelopeKeys {
		if _, callerSupplied := updates[key]; callerSupplied {
			continue
		}
		if spec != nil && spec.ResolvedFields != nil {
			if _, declared := spec.ResolvedFields[key]; declared {
				continue
			}
		}
		delete(existing, key)
		delete(previous, key)
	}
}

// hasNonEmptyMetadataValue reports whether obj[key] holds a non-nil, non-empty string
// or non-zero timestamp value (handles yaml.v3 time.Time and string representations).
func hasNonEmptyMetadataValue(obj map[string]any, key string) bool {
	if obj == nil {
		return false
	}
	v, ok := obj[key]
	if !ok || v == nil {
		return false
	}
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed) != ""
	case time.Time:
		return !typed.IsZero()
	default:
		return true
	}
}
