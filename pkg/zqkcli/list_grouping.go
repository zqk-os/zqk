package internal

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/storage"

	"github.com/zqk-os/zqk/pkg/objects"
)

// groupResults groups objects by a specified field
// For visibility grouping, resolves visibility from object spec if not present on object
func groupResults(result *storage.QueryResult, groupBy string) *storage.QueryResult {
	if result == nil || len(result.Objects) == 0 {
		return result
	}

	groups := make(map[string][]map[string]any)
	var specLoader *objects.SpecLoader
	if groupBy == objects.FieldKeyVisibility {
		specLoader = objects.NewSpecLoader("")
	}

	groupFields := parseGroupByFields(groupBy)
	for _, obj := range result.Objects {
		if obj == nil {
			continue
		}
		ensureObjectID(obj)

		objKind := objects.GetString(obj, objects.FieldKeyKind)
		groupKeyParts := make([]string, 0, len(groupFields))
		for _, field := range groupFields {
			groupKeyParts = append(groupKeyParts, resolveGroupFieldPart(obj, field, objKind, specLoader))
		}
		groupKey := strings.Join(groupKeyParts, ", ")
		groups[groupKey] = append(groups[groupKey], obj)
	}

	groupedResult := &storage.QueryResult{
		Objects: result.Objects,
		Groups:  groups,
		Meta:    result.Meta,
	}
	if groupedResult.Meta == nil {
		groupedResult.Meta = make(map[string]any)
	}
	groupedResult.Meta["total_groups"] = len(groups)
	return groupedResult
}

func parseGroupByFields(groupBy string) []string {
	groupFields := strings.Split(groupBy, ",")
	for i := range groupFields {
		groupFields[i] = strings.TrimSpace(groupFields[i])
	}
	return groupFields
}

func resolveGroupFieldPart(obj map[string]any, field, objKind string, specLoader *objects.SpecLoader) string {
	// Lifecycle definitions and object_specs are always internal system objects when grouped by visibility.
	if field == objects.FieldKeyVisibility && (objKind == internalKindLifecycle || objKind == internalKindObjectSpec) {
		obj[objects.FieldKeyVisibility] = internalSourceInternal
		return internalSourceInternal
	}
	if val, ok := obj[field]; ok && val != nil && val != emptyValue {
		if str, isStr := val.(string); isStr {
			return str
		}
		return fmt.Sprintf("%v", val)
	}
	if field == objects.FieldKeyVisibility {
		return resolveVisibilityGroupPart(obj, objKind, specLoader)
	}
	return "(none)"
}

func resolveVisibilityGroupPart(obj map[string]any, objKind string, specLoader *objects.SpecLoader) string {
	if objKind == internalKindLifecycle || objKind == internalKindObjectSpec {
		obj[objects.FieldKeyVisibility] = internalSourceInternal
		return internalSourceInternal
	}
	if specLoader == nil || objKind == emptyValue {
		return "(none)"
	}
	spec, err := specLoader.LoadSpecWithInheritance(objKind + ".yaml")
	if err != nil || spec == nil {
		return "(none)"
	}
	if spec.Visibility != emptyValue {
		obj[objects.FieldKeyVisibility] = spec.Visibility
		return spec.Visibility
	}
	if spec.Extends == emptyValue {
		return "(none)"
	}
	parentSpec, err := specLoader.LoadSpecWithInheritance(spec.Extends + ".yaml")
	if err != nil || parentSpec == nil || parentSpec.Visibility == emptyValue {
		return "(none)"
	}
	obj[objects.FieldKeyVisibility] = parentSpec.Visibility
	return parentSpec.Visibility
}

// ensureObjectID ensures an object has an 'id' field
// If missing, tries to generate one from other fields or uses a fallback
func ensureObjectID(obj map[string]any) {
	if obj == nil {
		return
	}
	// Check if ID already exists
	if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
		return // ID already present
	}

	// Try to get ID from various possible fields
	// Some objects might use different field names
	if id := objects.GetString(obj, "_id"); id != emptyValue {
		obj[objects.FieldKeyID] = id
		return
	}

	// For lifecycle definitions, use the filename-based ID
	if kind, _ := obj[objects.FieldKeyKind].(string); kind == internalKindLifecycle {
		if filePath, ok := obj[objects.FieldKeyFilePath].(string); ok {
			// Extract ID from filename
			baseName := filepath.Base(filePath)
			id := strings.TrimSuffix(baseName, filepath.Ext(baseName))
			if id != emptyValue {
				obj[objects.FieldKeyID] = id
				return
			}
		}
		// Fallback: use object_type + "_lifecycle"
		if objectType := objects.GetString(obj, objects.FieldKeyObjectType); objectType != emptyValue {
			obj[objects.FieldKeyID] = objectType + "_lifecycle"
			return
		}
	}

	// For object specs, use ontology as ID
	if kind, _ := obj[objects.FieldKeyKind].(string); kind == internalKindObjectSpec {
		if ontology := objects.GetString(obj, objects.FieldKeyOntology); ontology != emptyValue {
			obj[objects.FieldKeyID] = ontology
			return
		}
		// Fallback: use filename
		if filePath, ok := obj[objects.FieldKeyFilePath].(string); ok {
			baseName := filepath.Base(filePath)
			id := strings.TrimSuffix(baseName, filepath.Ext(baseName))
			if id != emptyValue {
				obj[objects.FieldKeyID] = id
				return
			}
		}
	}

	// Last resort: use kind + a hash or index if available
	// For now, we'll leave it as missing rather than generating a fake ID
	// This ensures we don't mask the problem
}
