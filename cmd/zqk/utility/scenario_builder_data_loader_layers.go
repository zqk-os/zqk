package utility

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// layerProcessingState holds the state needed for processing layers
type layerProcessingState struct {
	referenceCache      map[string]bool
	referenceCacheMu    *sync.Mutex
	idStream            map[string]string
	idStreamMu          *sync.Mutex
	activeValidations   *sync.WaitGroup
	validationCounter   *int
	validationCounterMu *sync.Mutex
}

func buildLayerObjectMeta(kind, objID string, objIndex, layerIndex int, err error) map[string]any {
	meta := map[string]any{
		objects.FieldKeyKind: kind,
		objects.FieldKeyID:   objID,
		"error":              err.Error(),
	}
	if layerIndex >= 0 {
		meta[objects.FieldKeyLayer] = layerIndex + 1
		meta["object_index"] = objIndex
	} else {
		meta["index"] = objIndex
	}
	return meta
}

func (sb *ScenarioBuilder) prepareAndValidateLayerObject(
	ctx context.Context,
	obj map[string]any,
	kind, objID string,
	objIndex, layerIndex int,
) error {
	if err := sb.prepareObjectFromDataFile(obj, kind); err != nil {
		status := scenarioBuilderStatusWarning
		msg := "Failed to prepare object"
		if strings.Contains(err.Error(), "missing required fields") ||
			strings.Contains(err.Error(), "validation failed") ||
			strings.Contains(err.Error(), "cannot create") {
			status = scenarioBuilderStatusError
			msg = "Object validation failed, skipping"
		}
		sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, status, msg,
			buildLayerObjectMeta(kind, objID, objIndex, layerIndex, err))
		return err
	}

	if err := sb.validateObjectBeforeCreation(obj, kind); err != nil {
		sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusError,
			"Object validation failed after preparation, skipping",
			buildLayerObjectMeta(kind, objID, objIndex, layerIndex, err))
		return err
	}
	return nil
}

func (sb *ScenarioBuilder) createObjectWithPanicRecovery(
	ctx, createCtx context.Context,
	obj map[string]any,
	kind, objID string,
	layerIndex int,
) (createErr error) {
	defer func() {
		if r := recover(); r != nil {
			panicStr := fmt.Sprintf("%v", r)
			if strings.Contains(panicStr, "negative WaitGroup counter") {
				createErr = errfmt.Errorf("storage operation panicked (WaitGroup error): %v", r)
				meta := map[string]any{
					objects.FieldKeyKind: kind,
					"panic":              panicStr,
				}
				if layerIndex >= 0 {
					meta["object_id"] = objID
					meta[objects.FieldKeyLayer] = layerIndex + 1
				} else {
					meta[objects.FieldKeyID] = objID
				}
				sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
					fmt.Sprintf("Recovered WaitGroup panic from storage.Create: %v", r), meta)
			} else {
				panic(r)
			}
		}
	}()
	return sb.storage.Create(createCtx, sb.secCtx, obj)
}

func recordObjectIDsInState(state *layerProcessingState, obj map[string]any, kind, objID, finalID string) {
	withLock(state.idStreamMu, func() {
		state.idStream[finalID] = finalID
		if objID != emptyValue && objID != finalID {
			state.idStream[objID] = finalID
		}
		if kind == objects.KindAccount {
			if username := objects.GetString(obj, objects.FieldKeyUsername); username != emptyValue {
				accountID := "" // ACC-* from storage;
				if accountID == finalID {
					state.idStream[username] = finalID
				}
			}
		}
	})

	withLock(state.referenceCacheMu, func() {
		state.referenceCache[finalID] = true
	})
}

func (sb *ScenarioBuilder) ensureCreatedObjectIDCache(ctx, createCtx context.Context, kind, finalID string) {
	cache := system.GetGlobalObjectIDCache()
	entry, exists := cache.Get(finalID)
	if exists && entry != nil && entry.FilePath != emptyValue {
		return
	}

	filePath := emptyValue
	if cacheCtx := pkgctx.GetCacheContext(createCtx); cacheCtx != nil && cacheCtx.FilePath != emptyValue {
		filePath = cacheCtx.FilePath
	}
	if filePath == emptyValue {
		filePath = sb.reconstructFilePath(finalID, kind)
	}
	if filePath != emptyValue {
		if err := sb.updateObjectIDCacheSync(finalID, kind, filePath); err != nil {
			sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
				"Failed to update ObjectIDCache after creation",
				map[string]any{
					"object_id":              finalID,
					objects.FieldKeyKind:     kind,
					objects.FieldKeyFilePath: filePath,
					"error":                  err.Error(),
				})
		}
	}
}

func isDuplicateStorageError(err error) bool {
	return strings.Contains(err.Error(), "already exists") ||
		strings.Contains(err.Error(), "duplicate") ||
		err == storagepkg.ErrObjectExists
}

func (sb *ScenarioBuilder) handleDuplicateObjectCreation(
	ctx context.Context,
	obj map[string]any,
	kind, objKind, objID string,
	objIndex, layerIndex int,
	state *layerProcessingState,
	createErr error,
) (bool, error) {
	if !sb.force {
		return false, nil
	}

	updateID := objID
	if idFromObj := objects.GetString(obj, objects.FieldKeyID); idFromObj != emptyValue {
		updateID = idFromObj
	}
	if updateID == emptyValue {
		meta := map[string]any{objects.FieldKeyKind: kind}
		if layerIndex >= 0 {
			meta[objects.FieldKeyLayer] = layerIndex + 1
			meta["object_index"] = objIndex
		} else {
			meta["index"] = objIndex
		}
		sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Cannot update object with --force: no ID available", meta)
		return false, createErr
	}

	updateCtx := pkgctx.WithCacheUpdate(ctx, updateID, objKind, "")
	cleanUpdates := cleanObjectForUpdate(obj)
	if updateErr := sb.storage.Update(updateCtx, sb.secCtx, updateID, cleanUpdates); updateErr != nil {
		sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Failed to update existing object with --force",
			map[string]any{
				"object_id":          updateID,
				objects.FieldKeyKind: kind,
				"error":              updateErr.Error(),
			})
		return false, updateErr
	}

	recordObjectIDsInState(state, obj, kind, objID, updateID)
	withLock(&sb.generatedMu, func() {
		sb.generated[kind]++
	})
	if cacheCtx := pkgctx.GetCacheContext(updateCtx); cacheCtx != nil && cacheCtx.FilePath != emptyValue {
		if err := sb.updateObjectIDCacheSync(updateID, kind, cacheCtx.FilePath); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	return true, nil
}

func (sb *ScenarioBuilder) persistObjectInScope(
	ctx context.Context,
	obj map[string]any,
	kind, objID string,
	objIndex, layerIndex int,
	state *layerProcessingState,
) (bool, error) {
	objKind := objects.GetString(obj, objects.FieldKeyKind)
	if objKind == emptyValue {
		objKind = kind
	}

	createCtx := pkgctx.WithCacheUpdate(ctx, objID, objKind, "")
	defer sb.trackValidationScope(ctx, state, kind, objID, layerIndex)()

	createErr := sb.createObjectWithPanicRecovery(ctx, createCtx, obj, kind, objID, layerIndex)
	if createErr != nil {
		if isDuplicateStorageError(createErr) {
			return sb.handleDuplicateObjectCreation(ctx, obj, kind, objKind, objID, objIndex, layerIndex, state, createErr)
		}
		sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusError,
			fmt.Sprintf("Failed to create object: %v", createErr),
			buildLayerObjectMeta(kind, objID, objIndex, layerIndex, createErr))
		return false, createErr
	}

	finalID := objects.GetString(obj, objects.FieldKeyID)
	if finalID == emptyValue {
		finalID = objID
	}
	if finalID != emptyValue {
		recordObjectIDsInState(state, obj, kind, objID, finalID)
		sb.ensureCreatedObjectIDCache(ctx, createCtx, kind, finalID)
	}

	withLock(&sb.generatedMu, func() {
		sb.generated[kind]++
	})
	return true, nil
}

// createObjectInLayer creates a single object within a layer (goroutine body)
// This function is called from within a goroutine for parallel processing
func (sb *ScenarioBuilder) createObjectInLayer(
	ctx context.Context,
	obj map[string]any,
	objIndex, layerIndex int,
	state *layerProcessingState,
	layerCreatedMu, layerSkippedMu *sync.Mutex,
	layerCreated *int,
) error {
	kind := objects.GetString(obj, objects.FieldKeyKind)
	objID := objects.GetString(obj, objects.FieldKeyID)

	sb.resolveReferencesFromIDStream(obj, state.idStream, state.idStreamMu)

	if err := sb.prepareAndValidateLayerObject(ctx, obj, kind, objID, objIndex, layerIndex); err != nil {
		return err
	}

	created, err := sb.persistObjectInScope(ctx, obj, kind, objID, objIndex, layerIndex, state)
	if err != nil {
		return err
	}
	if created {
		withLock(layerCreatedMu, func() {
			*layerCreated++
		})
	}
	return nil
}

// processObjectsSequentially processes objects sequentially (legacy fallback)
// This is used when layers are not available for backward compatibility
// Returns the number of objects created and skipped
func (sb *ScenarioBuilder) processObjectsSequentially(ctx context.Context, state *layerProcessingState) (created, skipped int) {
	for i, obj := range sb.dataFileObjects {
		kind := objects.GetString(obj, objects.FieldKeyKind)
		objID := objects.GetString(obj, objects.FieldKeyID)

		sb.resolveReferencesFromIDStream(obj, state.idStream, state.idStreamMu)

		if err := sb.verifyReferencedObjectsExistMemoized(ctx, obj, kind, state.idStream, state.idStreamMu, state.referenceCache, state.referenceCacheMu); err != nil {
			sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusError,
				fmt.Sprintf("Referenced objects do not exist: %v", err),
				buildLayerObjectMeta(kind, objID, i, -1, err))
			skipped++
			continue
		}

		if err := sb.prepareAndValidateLayerObject(ctx, obj, kind, objID, i, -1); err != nil {
			skipped++
			continue
		}

		persisted, err := sb.persistObjectInScope(ctx, obj, kind, objID, i, -1, state)
		if err != nil || !persisted {
			skipped++
			continue
		}
		created++
	}
	return created, skipped
}

func (sb *ScenarioBuilder) trackValidationScope(ctx context.Context, state *layerProcessingState, kind, objID string, layerIndex int) func() {
	state.activeValidations.Add(1)
	withLock(state.validationCounterMu, func() {
		*state.validationCounter++
	})
	return func() {
		defer func() {
			if r := recover(); r != nil {
				meta := map[string]any{
					objects.FieldKeyKind: kind,
					objects.FieldKeyID:   objID,
					"panic":              fmt.Sprintf("%v", r),
				}
				if layerIndex >= 0 {
					meta[objects.FieldKeyLayer] = layerIndex + 1
				}
				sb.emitCoordinatorEvent(ctx, ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
					fmt.Sprintf("Recovered from WaitGroup panic in defer: %v", r), meta)
			}
		}()
		state.activeValidations.Done()
		withLock(state.validationCounterMu, func() {
			*state.validationCounter--
		})
	}
}

// cleanObjectForUpdate strips system provenance and immutable identity fields from an update payload
func cleanObjectForUpdate(obj map[string]any) map[string]any {
	cleaned := make(map[string]any, len(obj))
	for k, v := range obj {
		switch k {
		case objects.FieldKeyID, objects.FieldKeyKind,
			objects.FieldKeyCreatedAt, objects.FieldKeyCreatedBy,
			objects.FieldKeyUpdatedAt, objects.FieldKeyUpdatedBy:
			continue
		default:
			cleaned[k] = v
		}
	}
	return cleaned
}
