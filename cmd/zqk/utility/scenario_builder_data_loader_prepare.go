package utility

import (
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func stripLegacyAccountID(obj map[string]any, kind string) {
	if kind == objects.KindAccount {
		if id := objects.GetString(obj, objects.FieldKeyID); strings.HasPrefix(id, "account:") {
			delete(obj, objects.FieldKeyID)
		}
	}
}

func (sb *ScenarioBuilder) resolveLifecycleLoader() *objects.LifecycleLoader {
	if fileStorage, ok := sb.storage.(*storagepkg.FileObjectStorage); ok {
		if loader := fileStorage.GetLifecycleLoader(); loader != nil {
			return loader
		}
	}
	return objects.GetGlobalLifecycleLoader()
}

func (sb *ScenarioBuilder) resolveInitialLifecycleStatus(obj map[string]any, kind string) string {
	if status := objects.GetString(obj, objects.FieldKeyStatus); status != emptyValue {
		return status
	}

	lifecycle, err := sb.resolveLifecycleLoader().LoadLifecycle(kind)
	if err != nil {
		sb.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Failed to load lifecycle, using defaults",
			map[string]any{
				objects.FieldKeyKind: kind,
				"error":              err,
			})
		return "proposed"
	}

	if lifecycle == nil || len(lifecycle.Statuses) == 0 {
		return "proposed"
	}
	for _, status := range lifecycle.Statuses {
		if status.Origin {
			return status.Value
		}
	}
	return lifecycle.Statuses[0].Value
}

func (sb *ScenarioBuilder) tryBuildInstance(obj map[string]any, kind, schemaVersion, id, statusValue string) (map[string]any, bool) {
	builder := instancebuilders.NewForKind(kind, schemaVersion)
	builder.SetID(id)

	for key, value := range obj {
		if key == objects.FieldKeyID || key == objects.FieldKeyKind || key == objects.FieldKeySchemaVersion || key == objects.FieldKeyStatus {
			continue
		}
		builder.SetField(key, value)
	}
	builder.SetStatus(statusValue)

	builtObj, err := builder.Build()
	if err != nil {
		sb.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Failed to build instance, using direct field setting",
			map[string]any{
				objects.FieldKeyKind: kind,
				"error":              err.Error(),
			})
		return nil, false
	}

	return builtObj, true
}

func (sb *ScenarioBuilder) buildInstanceWithBuilder(obj map[string]any, kind, schemaVersion, id, statusValue string) (bool, error) {
	builtObj, ok := sb.tryBuildInstance(obj, kind, schemaVersion, id, statusValue)
	if !ok {
		return false, nil
	}

	for k, v := range builtObj {
		obj[k] = v
	}
	obj[objects.FieldKeyKind] = kind
	if err := sb.setFieldsDirectly(obj, kind); err != nil {
		return false, err
	}
	return true, nil
}

// prepareObjectFromDataFile prepares an object from data file with required fields
func (sb *ScenarioBuilder) prepareObjectFromDataFile(obj map[string]any, kind string) error {
	schemaVersion := objects.GetString(obj, objects.FieldKeySchemaVersion)
	if schemaVersion == emptyValue {
		schemaVersion = objects.DefaultSchemaVersion
		obj[objects.FieldKeySchemaVersion] = schemaVersion
	}

	statusValue := sb.resolveInitialLifecycleStatus(obj, kind)
	stripLegacyAccountID(obj, kind)

	if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
		built, err := sb.buildInstanceWithBuilder(obj, kind, schemaVersion, id, statusValue)
		if err != nil {
			return err
		}
		if built {
			return nil
		}
	}

	if obj[objects.FieldKeyKind] == nil || obj[objects.FieldKeyKind] == emptyValue {
		obj[objects.FieldKeyKind] = kind
	}

	if err := sb.validateObjectBeforeCreation(obj, kind); err != nil {
		return errfmt.Newf("object validation failed after preparation").Wrap(err)
	}

	return nil
}

// setFieldsDirectly sets required fields directly in the object map
func (sb *ScenarioBuilder) setFieldsDirectly(obj map[string]any, kind string) error {
	if _, ok := obj[objects.FieldKeySchemaVersion]; !ok {
		obj[objects.FieldKeySchemaVersion] = objects.DefaultSchemaVersion
	}

	if _, ok := obj[objects.FieldKeyOriginProject]; !ok {
		obj[objects.FieldKeyOriginProject] = "zqk"
	}
	if _, ok := obj[objects.FieldKeyOriginSystem]; !ok {
		obj[objects.FieldKeyOriginSystem] = "zqk"
	}
	if _, ok := obj[objects.FieldKeyNamespaceID]; !ok {
		obj[objects.FieldKeyNamespaceID] = "zqk:kernel"
	}

	if _, ok := obj[objects.FieldKeyCreatedBy]; !ok {
		obj[objects.FieldKeyCreatedBy] = pkgctx.SystemAccountID
	}
	if _, ok := obj[objects.FieldKeyUpdatedBy]; !ok {
		obj[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
	}

	now := zqktime.NowLayoutUTC(zqktime.LayoutObjectDateTimeZ)
	if _, ok := obj[objects.FieldKeyCreatedAt]; !ok {
		obj[objects.FieldKeyCreatedAt] = now
	}
	if _, ok := obj[objects.FieldKeyUpdatedAt]; !ok {
		obj[objects.FieldKeyUpdatedAt] = now
	}

	stripLegacyAccountID(obj, kind)

	if _, hasID := obj[objects.FieldKeyID]; hasID && obj[objects.FieldKeyID] == emptyValue {
		delete(obj, objects.FieldKeyID)
	}

	return nil
}

// validateObjectBeforeCreation validates that an object has minimum required fields before creation
// Returns error if object is missing critical fields that would cause creation to fail
func (sb *ScenarioBuilder) validateObjectBeforeCreation(obj map[string]any, kind string) error {
	if objKind := objects.GetString(obj, objects.FieldKeyKind); objKind == emptyValue {
		if kind != emptyValue {
			obj[objects.FieldKeyKind] = kind
		} else {
			return errfmt.Errorf("object missing required field: kind")
		}
	}

	if id, hasID := obj[objects.FieldKeyID]; hasID {
		if idStr, ok := id.(string); ok && idStr == emptyValue {
			delete(obj, objects.FieldKeyID)
		}
	}

	stripLegacyAccountID(obj, kind)

	if _, ok := obj[objects.FieldKeySchemaVersion]; !ok {
		obj[objects.FieldKeySchemaVersion] = objects.DefaultSchemaVersion
	}

	return nil
}
