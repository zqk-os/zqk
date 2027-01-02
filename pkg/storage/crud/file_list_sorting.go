package crud

import (
	"fmt"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func compareOrderedValues(valI, valJ any, sortAsc bool) bool {
	cmp := CompareValues(valI, valJ)
	if cmp == 0 {
		return false
	}
	less := cmp < 0
	if !sortAsc {
		less = !less
	}
	return less
}

// SortParsedObjectsSlice sorts parsed objects by sortBy using typed field access.
func SortParsedObjectsSlice(parsedObjects []*objects.ParsedObject, sortBy string, sortAsc bool) {
	sort.Slice(parsedObjects, func(i, j int) bool {
		valI, existsI := parsedObjects[i].GetField(sortBy)
		valJ, existsJ := parsedObjects[j].GetField(sortBy)

		if !existsI && !existsJ {
			return false
		}
		if !existsI || valI == nil {
			return false
		}
		if !existsJ || valJ == nil {
			return true
		}

		return compareOrderedValues(valI, valJ, sortAsc)
	})
}

// SortObjects sorts raw object maps by the specified field.
//
//nolint:unused // Legacy function - reserved for backward compatibility
func SortObjects(objList []map[string]any, sortBy string, sortAsc bool) {
	sort.Slice(objList, func(i, j int) bool {
		valI := objList[i][sortBy]
		valJ := objList[j][sortBy]

		if valI == nil && valJ == nil {
			if sortBy != objects.FieldKeyID {
				return compareOrderedValues(objList[i][objects.FieldKeyID], objList[j][objects.FieldKeyID], true)
			}
			return false
		}
		if valI == nil {
			return false
		}
		if valJ == nil {
			return true
		}

		if compareOrderedValues(valI, valJ, sortAsc) {
			return true
		}
		if compareOrderedValues(valJ, valI, sortAsc) {
			return false
		}
		if sortBy != objects.FieldKeyID {
			return compareOrderedValues(objList[i][objects.FieldKeyID], objList[j][objects.FieldKeyID], true)
		}
		return false
	})
}

// GroupObjects groups objects by a field or comma-separated fields, normalizing kernel ref fields.
func GroupObjects(objList []map[string]any, groupBy string, maxGroups int) map[string][]map[string]any {
	return GroupObjectsWithOptions(objList, groupBy, maxGroups, true)
}

// GroupObjectsWithOptions groups objects by a field or comma-separated fields.
// When resolveRefFields is true, kernel object reference fields use KernelObjectRefGroupKey.
func GroupObjectsWithOptions(objList []map[string]any, groupBy string, maxGroups int, resolveRefFields bool) map[string][]map[string]any {
	groups := make(map[string][]map[string]any)

	groupFields := strings.Split(groupBy, ",")
	for i := range groupFields {
		groupFields[i] = strings.TrimSpace(groupFields[i])
	}

	for _, obj := range objList {
		var groupValueParts []string
		for _, field := range groupFields {
			if resolveRefFields && objects.IsKernelObjectRefField(field) {
				groupValueParts = append(groupValueParts, kernelRefListGroupKey(obj, field))
				continue
			}
			if val, ok := obj[field]; ok && val != nil && fmt.Sprintf("%v", val) != "" {
				groupValueParts = append(groupValueParts, fmt.Sprintf("%v", val))
			} else {
				groupValueParts = append(groupValueParts, "")
			}
		}
		groupValue := strings.Join(groupValueParts, ", ")

		groups[groupValue] = append(groups[groupValue], obj)
	}

	if maxGroups > 0 && len(groups) > maxGroups {
		keys := strutil.SortedStringKeys(groups)
		limited := make(map[string][]map[string]any, maxGroups)
		for i := 0; i < maxGroups && i < len(keys); i++ {
			limited[keys[i]] = groups[keys[i]]
		}
		return limited
	}

	return groups
}

// kernelRefListGroupKey groups kernel ref fields by bound IDs. A present empty
// slice stays "[]" so draft-plane objects that materialize empty refs group with
// the listed field value; a missing/nil ref stays in the empty group.
func kernelRefListGroupKey(obj map[string]any, field string) string {
	key := objects.KernelObjectRefGroupKey(obj, field)
	if key != "" {
		return key
	}
	if emptyKernelRefSlicePresent(obj, field) {
		return "[]"
	}
	return ""
}

func emptyKernelRefSlicePresent(obj map[string]any, field string) bool {
	if obj == nil {
		return false
	}
	singular, plural, ok := objects.KernelRefFieldPair(field)
	if !ok {
		return isEmptySliceValue(obj[field])
	}
	return isEmptySliceValue(obj[field]) || isEmptySliceValue(obj[plural]) || isEmptySliceValue(obj[singular])
}

func isEmptySliceValue(v any) bool {
	switch s := v.(type) {
	case []any:
		return len(s) == 0
	case []string:
		return len(s) == 0
	default:
		return false
	}
}

// FlattenGroups converts grouped objects back to a flat list sorted by group key.
func FlattenGroups(groups map[string][]map[string]any) []map[string]any {
	var result []map[string]any
	for _, key := range strutil.SortedStringKeys(groups) {
		result = append(result, groups[key]...)
	}
	return result
}
