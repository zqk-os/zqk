package utility

import (
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
)

// objectRefs represents the references from an object
type objectRefs struct {
	objID      string
	kind       string
	obj        map[string]any
	references []string // List of referenced object IDs
}

// buildDependencyGraphAndSort builds a dependency graph from objects and returns them grouped by dependency layers
// Each layer contains objects that can be created in parallel (they have no dependencies on each other)
// Layers are returned in order (layer 0 first, then layer 1, etc.) - each layer must complete before the next starts
// This enables breadth-first parallel processing: objects in the same layer are created concurrently
func (sb *ScenarioBuilder) buildDependencyGraphAndSort(objList []map[string]any) ([][]map[string]any, error) {
	objectMap, objectRefsList := collectObjectRefs(objList)
	dependencies, allObjIDs := buildObjectDependencyMap(objectRefsList, objectMap)
	layers := buildTopologicalLayers(objectMap, objectRefsList, dependencies, allObjIDs)
	return layers, nil
}

func extractReferenceIDsFromFields(refFields map[string]any) []string {
	references := make([]string, 0)
	for _, refValue := range refFields {
		switch v := refValue.(type) {
		case string:
			if v != emptyValue {
				references = append(references, v)
			}
		case []any:
			for _, item := range v {
				if str, ok := item.(string); ok && str != emptyValue {
					references = append(references, str)
				}
			}
		case []string:
			references = append(references, v...)
		}
	}
	return references
}

func collectObjectRefs(objList []map[string]any) (map[string]map[string]any, []objectRefs) {
	objectMap := make(map[string]map[string]any)
	objectRefsList := make([]objectRefs, 0, len(objList))
	yamlParser := parser.NewYAMLParser()

	for _, obj := range objList {
		objID := objects.GetString(obj, objects.FieldKeyID)
		kind := objects.GetString(obj, objects.FieldKeyKind)
		references := extractReferenceIDsFromFields(yamlParser.ExtractReferenceFields(obj))

		if objID != emptyValue {
			objectMap[objID] = obj
		}

		// Also index by account username for account:username format
		if kind == objects.KindAccount {
			if username := objects.GetString(obj, objects.FieldKeyUsername); username != emptyValue {
				accountID := "ACC-" + strings.ToUpper(username)
				objectMap[accountID] = obj
				if objID == emptyValue {
					obj[objects.FieldKeyID] = accountID
					objID = accountID
				}
			}
		}

		objectRefsList = append(objectRefsList, objectRefs{
			objID:      objID,
			kind:       kind,
			obj:        obj,
			references: references,
		})
	}
	return objectMap, objectRefsList
}

func resolveAccountDependencyID(refID string, objectMap map[string]map[string]any) string {
	if !strings.HasPrefix(refID, "account:") {
		return ""
	}
	username := strings.TrimPrefix(refID, "account:")
	if accountObj, exists := objectMap[refID]; exists {
		if accountID := objects.GetString(accountObj, objects.FieldKeyID); accountID != emptyValue && accountID != refID {
			if _, exists2 := objectMap[accountID]; exists2 {
				return accountID
			}
		}
		return ""
	}
	if accountObj, exists := objectMap[username]; exists {
		if objects.GetString(accountObj, objects.FieldKeyKind) == objects.KindAccount {
			return objects.GetString(accountObj, objects.FieldKeyID)
		}
	}
	return ""
}

func buildObjectDependencyMap(objectRefsList []objectRefs, objectMap map[string]map[string]any) (map[string][]string, map[string]bool) {
	dependencies := make(map[string][]string)
	allObjIDs := make(map[string]bool)

	for _, objRef := range objectRefsList {
		if objRef.objID == emptyValue {
			continue
		}
		allObjIDs[objRef.objID] = true
		deps := make([]string, 0)
		for _, refID := range objRef.references {
			if _, exists := objectMap[refID]; exists {
				deps = append(deps, refID)
			}
			if accountDepID := resolveAccountDependencyID(refID, objectMap); accountDepID != emptyValue {
				deps = append(deps, accountDepID)
			}
		}
		if len(deps) > 0 {
			dependencies[objRef.objID] = deps
		}
	}
	return dependencies, allObjIDs
}

func buildTopologicalLayers(
	objectMap map[string]map[string]any,
	objectRefsList []objectRefs,
	dependencies map[string][]string,
	allObjIDs map[string]bool,
) [][]map[string]any {
	layers := make([][]map[string]any, 0)
	inDegree := make(map[string]int)
	reverseDeps := make(map[string][]string)

	for objID, deps := range dependencies {
		for _, dep := range deps {
			reverseDeps[dep] = append(reverseDeps[dep], objID)
		}
	}

	allObjIDKeys := make([]string, 0, len(allObjIDs))
	for objID := range allObjIDs {
		allObjIDKeys = append(allObjIDKeys, objID)
	}
	sort.Strings(allObjIDKeys)

	for _, objID := range allObjIDKeys {
		inDegree[objID] = len(dependencies[objID])
	}

	processed := make(map[string]bool)
	for {
		currentLayer := collectReadyLayerIDs(allObjIDKeys, processed, inDegree)
		if len(currentLayer) == 0 {
			break
		}
		sort.Strings(currentLayer)

		layerObjects := make([]map[string]any, 0, len(currentLayer))
		for _, objID := range currentLayer {
			processed[objID] = true
			if obj, exists := objectMap[objID]; exists {
				layerObjects = append(layerObjects, obj)
			}
		}
		if len(layerObjects) > 0 {
			layers = append(layers, layerObjects)
		}

		decrementDependentInDegrees(currentLayer, reverseDeps, allObjIDs, processed, inDegree)
	}

	if orphanLayer := collectOrphanLayer(objectRefsList, processed); len(orphanLayer) > 0 {
		layers = append(layers, orphanLayer)
	}
	return layers
}

func collectReadyLayerIDs(allObjIDKeys []string, processed map[string]bool, inDegree map[string]int) []string {
	ready := make([]string, 0)
	for _, objID := range allObjIDKeys {
		if !processed[objID] && inDegree[objID] == 0 {
			ready = append(ready, objID)
		}
	}
	return ready
}

func decrementDependentInDegrees(
	currentLayer []string,
	reverseDeps map[string][]string,
	allObjIDs map[string]bool,
	processed map[string]bool,
	inDegree map[string]int,
) {
	for _, objID := range currentLayer {
		dependentIDs := reverseDeps[objID]
		sort.Strings(dependentIDs)
		for _, dependentID := range dependentIDs {
			if allObjIDs[dependentID] && !processed[dependentID] {
				inDegree[dependentID]--
			}
		}
	}
}

func collectOrphanLayer(objectRefsList []objectRefs, processed map[string]bool) []map[string]any {
	orphanLayer := make([]map[string]any, 0)
	for _, objRef := range objectRefsList {
		if objRef.objID == emptyValue || !processed[objRef.objID] {
			orphanLayer = append(orphanLayer, objRef.obj)
		}
	}
	return orphanLayer
}

// usesContentAddressableStorage checks if a kind uses content-addressable storage
// This is a simplified check - in reality, we'd need to query the storage layer
func (sb *ScenarioBuilder) usesContentAddressableStorage(kind string) bool {
	// CAS kinds: account, keystore_entry
	casKinds := map[string]bool{
		objects.KindAccount:       true,
		objects.KindKeystoreEntry: true,
	}
	return casKinds[kind]
}
