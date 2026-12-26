package storage

import (
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/storage/crud"

	"github.com/zqk-os/zqk/pkg/objects"
)

// matchesFiltersParsed checks if a parsed object matches the given filters
// Uses typed fields for faster list operations, falls back to raw map for simple fields
func (f *FileObjectStorage) matchesFiltersParsed(parsed *objects.ParsedObject, filters map[string]any) bool {
	if len(filters) == 0 {
		return true
	}

	for field, filterValue := range filters {
		if field == "$or" {
			matched := false
			switch orList := filterValue.(type) {
			case []map[string]any:
				for _, subMap := range orList {
					if f.matchesFiltersParsed(parsed, subMap) {
						matched = true
						break
					}
				}
			case []any:
				for _, subItem := range orList {
					if subMap, ok := subItem.(map[string]any); ok {
						if f.matchesFiltersParsed(parsed, subMap) {
							matched = true
							break
						}
					}
				}
			}
			if !matched {
				return false
			}
			continue
		}

		if field == "$and" {
			switch andList := filterValue.(type) {
			case []map[string]any:
				for _, subMap := range andList {
					if !f.matchesFiltersParsed(parsed, subMap) {
						return false
					}
				}
			case []any:
				for _, subItem := range andList {
					if subMap, ok := subItem.(map[string]any); ok {
						if !f.matchesFiltersParsed(parsed, subMap) {
							return false
						}
					}
				}
			}
			continue
		}

		if objects.IsKernelObjectRefField(field) {
			if !kernelRefFilterMatches(parsed, field, filterValue, f) {
				return false
			}
			continue
		}

		// Try to get field from parsed object first (typed access)
		actualValue, fieldExists := parsed.GetField(field)
		if !fieldExists {
			// Fall back to raw map
			actualValue, fieldExists = parsed.Raw[field]
		}

		if field == objects.FieldKeyNamespaceID && parsed.Kind == objects.KindAuditEvent {
			continue
		}

		// Handle filter with operator (map syntax)
		if filterMap, ok := filterValue.(map[string]any); ok {
			// Check each operator in the map
			for opStr, opValue := range filterMap {
				operator := FilterOperator(opStr)
				// Get kind from parsed object for semantic type lookup
				kind, hasKind := parsed.GetField(objects.FieldKeyKind)
				_ = hasKind
				kindStr, hasKindStr := kind.(string)
				_ = hasKindStr
				if !f.matchesFilterOperator(actualValue, fieldExists, operator, opValue, kindStr, field) {
					return false
				}
			}
		} else {
			// Simple equality (backward compatible)
			if !fieldExists {
				return false
			}
			if !crud.CompareEqual(actualValue, filterValue) {
				return false
			}
		}
	}

	return true
}

// matchesFilters checks if an object matches the given filters
// Supports all filter operators for any property on the object
// This is the legacy version that works with raw maps
//
//nolint:unused // Legacy function - reserved for backward compatibility
func (f *FileObjectStorage) matchesFilters(obj, filters map[string]any) bool {
	if len(filters) == 0 {
		return true
	}

	for field, filterValue := range filters {
		if field == "$or" {
			matched := false
			switch orList := filterValue.(type) {
			case []map[string]any:
				for _, subMap := range orList {
					if f.matchesFilters(obj, subMap) {
						matched = true
						break
					}
				}
			case []any:
				for _, subItem := range orList {
					if subMap, ok := subItem.(map[string]any); ok {
						if f.matchesFilters(obj, subMap) {
							matched = true
							break
						}
					}
				}
			}
			if !matched {
				return false
			}
			continue
		}

		if field == "$and" {
			switch andList := filterValue.(type) {
			case []map[string]any:
				for _, subMap := range andList {
					if !f.matchesFilters(obj, subMap) {
						return false
					}
				}
			case []any:
				for _, subItem := range andList {
					if subMap, ok := subItem.(map[string]any); ok {
						if !f.matchesFilters(obj, subMap) {
							return false
						}
					}
				}
			}
			continue
		}

		if objects.IsKernelObjectRefField(field) {
			parsed := &objects.ParsedObject{Raw: obj}
			if !kernelRefFilterMatches(parsed, field, filterValue, f) {
				return false
			}
			continue
		}

		actualValue, fieldExists := obj[field]

		// Handle filter with operator (map syntax)
		if filterMap, ok := filterValue.(map[string]any); ok {
			// Check each operator in the map
			for opStr, opValue := range filterMap {
				operator := FilterOperator(opStr)
				// Get kind from object for semantic type lookup
				kind, _ := obj[objects.FieldKeyKind].(string)
				if !f.matchesFilterOperator(actualValue, fieldExists, operator, opValue, kind, field) {
					return false
				}
			}
		} else {
			// Simple equality (backward compatible)
			if !fieldExists {
				return false
			}
			if !crud.CompareEqual(actualValue, filterValue) {
				return false
			}
		}
	}

	return true
}

// getFieldSemanticType gets the semantic type for a field from the object spec
// Returns empty string if not found or if spec can't be loaded
func (f *FileObjectStorage) getFieldSemanticType(kind, fieldName string) string {
	if f.specLoader == nil {
		return ""
	}

	// Try to load spec for this kind
	config := GetStorageConfig()
	specFile := fmt.Sprintf("%s%s", kind, config.YAMLExtension)
	spec, err := f.specLoader.LoadSpecWithInheritance(specFile)
	if err != nil {
		return ""
	}

	// Check resolved fields for semantic_type
	if spec.ResolvedFields != nil {
		if fieldDef, ok := spec.ResolvedFields[fieldName]; ok {
			if fieldDefMap, ok := fieldDef.(map[string]any); ok {
				if semanticType := objects.GetString(fieldDefMap, "semantic_type"); semanticType != "" {
					return semanticType
				}
			}
		}
	}

	return ""
}

// crud.ParseTimestampForFilter parses a timestamp string into time.Time for filter operations
// Supports RFC3339, ISO8601, and common date formats
// Returns error if parsing fails (unlike the parseTimestamp in change_journal_reconstruction.go)

// crud.IsDateSemanticType checks if a semantic type is a date/time type

// matchesFilterOperator checks if a value matches a filter operator
// kind and fieldName are used for semantic type detection
func (f *FileObjectStorage) matchesFilterOperator(actualValue any, fieldExists bool, operator FilterOperator, filterValue any, kind, fieldName string) bool {
	if matched, handled := matchesTimestampRangeOperator(actualValue, fieldExists, operator, filterValue, fieldName); handled {
		return matched
	}

	switch operator {
	case OpBefore, OpAfter, OpOn, OpOnOrBefore, OpOnOrAfter:
		if !fieldExists {
			return false
		}
		if matched, ok := f.matchesSemanticDateOperator(actualValue, operator, filterValue, kind, fieldName); ok {
			return matched
		}
		if matched, ok := compareDateValues(actualValue, operator, filterValue); ok {
			return matched
		}
		return false

	case OpBetween:
		if !fieldExists {
			return false
		}
		return matchesBetweenOperator(actualValue, filterValue)

	case OpWithin:
		return false

	default:
		return f.matchesFilterOperatorGeneric(actualValue, fieldExists, operator, filterValue)
	}
}

func parseTimestampPair(actualValue, filterValue any) (time.Time, time.Time, bool) {
	actualTime, err1 := crud.ParseTimestampForFilter(actualValue)
	filterTime, err2 := crud.ParseTimestampForFilter(filterValue)
	if err1 != nil || err2 != nil {
		return time.Time{}, time.Time{}, false
	}
	return actualTime, filterTime, true
}

func matchesTimestampRangeOperator(actualValue any, fieldExists bool, operator FilterOperator, filterValue any, fieldName string) (bool, bool) {
	if !fieldExists || (fieldName != "created_at" && fieldName != "updated_at") {
		return false, false
	}
	switch operator {
	case OpGreaterThan, OpGreaterThanOrEqual, OpLessThan, OpLessThanOrEqual:
	default:
		return false, false
	}
	actualTime, filterTime, ok := parseTimestampPair(actualValue, filterValue)
	if !ok {
		return false, false
	}
	switch operator {
	case OpGreaterThan:
		return actualTime.After(filterTime), true
	case OpGreaterThanOrEqual:
		return actualTime.After(filterTime) || actualTime.Equal(filterTime), true
	case OpLessThan:
		return actualTime.Before(filterTime), true
	case OpLessThanOrEqual:
		return actualTime.Before(filterTime) || actualTime.Equal(filterTime), true
	default:
		return false, false
	}
}

func (f *FileObjectStorage) matchesSemanticDateOperator(actualValue any, operator FilterOperator, filterValue any, kind, fieldName string) (bool, bool) {
	if kind == emptyValue || fieldName == emptyValue {
		return false, false
	}
	if !crud.IsDateSemanticType(f.getFieldSemanticType(kind, fieldName)) {
		return false, false
	}
	return compareDateValues(actualValue, operator, filterValue)
}

func compareDateValues(actualValue any, operator FilterOperator, filterValue any) (bool, bool) {
	actualTime, filterTime, ok := parseTimestampPair(actualValue, filterValue)
	if !ok {
		return false, false
	}
	switch operator {
	case OpBefore:
		return actualTime.Before(filterTime), true
	case OpAfter:
		return actualTime.After(filterTime), true
	case OpOn:
		return actualTime.Equal(filterTime), true
	case OpOnOrBefore:
		return actualTime.Before(filterTime) || actualTime.Equal(filterTime), true
	case OpOnOrAfter:
		return actualTime.After(filterTime) || actualTime.Equal(filterTime), true
	default:
		return false, false
	}
}

func matchesBetweenOperator(actualValue, filterValue any) bool {
	rangeSlice, ok := filterValue.([]any)
	if !ok {
		strSlice, okStr := filterValue.([]string)
		if !okStr {
			return false
		}
		rangeSlice = make([]any, len(strSlice))
		for i, s := range strSlice {
			rangeSlice[i] = s
		}
	}
	if len(rangeSlice) != 2 {
		return false
	}
	actualTime, err1 := crud.ParseTimestampForFilter(actualValue)
	startTime, err2 := crud.ParseTimestampForFilter(rangeSlice[0])
	endTime, err3 := crud.ParseTimestampForFilter(rangeSlice[1])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	return (actualTime.Equal(startTime) || actualTime.After(startTime)) &&
		(actualTime.Equal(endTime) || actualTime.Before(endTime))
}

// matchesFilterOperatorGeneric handles generic operators (non-semantic)
func (f *FileObjectStorage) matchesFilterOperatorGeneric(actualValue any, fieldExists bool, operator FilterOperator, filterValue any) bool {
	if matched, handled := matchesGenericComparisonOp(actualValue, fieldExists, operator, filterValue); handled {
		return matched
	}
	if matched, handled := matchesGenericStringAndListOp(actualValue, fieldExists, operator, filterValue); handled {
		return matched
	}
	switch operator {
	case OpExists:
		exists, ok := filterValue.(bool)
		return ok && fieldExists == exists
	case OpIsNull:
		isNull, ok := filterValue.(bool)
		if !ok {
			return false
		}
		if isNull {
			return !fieldExists || actualValue == nil
		}
		return fieldExists && actualValue != nil
	default:
		return fieldExists && crud.CompareEqual(actualValue, filterValue)
	}
}

func matchesGenericComparisonOp(actualValue any, fieldExists bool, operator FilterOperator, filterValue any) (bool, bool) {
	switch operator {
	case OpEqual:
		return fieldExists && crud.CompareEqual(actualValue, filterValue), true
	case OpNotEqual:
		if !fieldExists {
			return true, true
		}
		return !crud.CompareEqual(actualValue, filterValue), true
	case OpGreaterThan:
		return fieldExists && crud.CompareValues(actualValue, filterValue) == 1, true
	case OpGreaterThanOrEqual:
		if !fieldExists {
			return false, true
		}
		cmp := crud.CompareValues(actualValue, filterValue)
		return cmp == 1 || cmp == 0, true
	case OpLessThan:
		return fieldExists && crud.CompareValues(actualValue, filterValue) == -1, true
	case OpLessThanOrEqual:
		if !fieldExists {
			return false, true
		}
		cmp := crud.CompareValues(actualValue, filterValue)
		return cmp == -1 || cmp == 0, true
	default:
		return false, false
	}
}

func matchesGenericStringAndListOp(actualValue any, fieldExists bool, operator FilterOperator, filterValue any) (bool, bool) {
	switch operator {
	case OpContains:
		return fieldExists && crud.StringContains(actualValue, filterValue), true
	case OpStartsWith:
		return fieldExists && crud.StringStartsWith(actualValue, filterValue), true
	case OpEndsWith:
		return fieldExists && crud.StringEndsWith(actualValue, filterValue), true
	case OpIn:
		return fieldExists && crud.ValueInList(actualValue, filterValue), true
	case OpNotIn:
		if !fieldExists {
			return true, true
		}
		return !crud.ValueInList(actualValue, filterValue), true
	case OpHas:
		return fieldExists && crud.ArrayContains(actualValue, filterValue), true
	case OpHasAll:
		return fieldExists && crud.ArrayContainsAll(actualValue, filterValue), true
	case OpHasAny:
		return fieldExists && crud.ArrayContainsAny(actualValue, filterValue), true
	default:
		return false, false
	}
}

// kernelRefFilterMatches treats singular *_ref and plural *_refs as one
// membership set so --filter workstream_ref=WS-X hits objects that only store the list.
func kernelRefFilterMatches(parsed *objects.ParsedObject, field string, filterValue any, f *FileObjectStorage) bool {
	ids := parsed.KernelObjectRefIDs(field)
	fieldExists := len(ids) > 0
	kindStr := ""
	if parsed != nil {
		kindStr = parsed.Kind
	}
	if filterMap, ok := filterValue.(map[string]any); ok {
		for opStr, opValue := range filterMap {
			operator := FilterOperator(opStr)
			if operator == OpEqual {
				switch sliceVal := opValue.(type) {
				case []string:
					if !crud.CompareEqual(ids, sliceVal) {
						return false
					}
					continue
				case []any:
					if !crud.CompareEqual(ids, sliceVal) {
						return false
					}
					continue
				default:
					if !crud.ArrayContains(ids, opValue) {
						return false
					}
					continue
				}
			}
			if !f.matchesFilterOperator(ids, fieldExists, operator, opValue, kindStr, field) {
				return false
			}
		}
		return true
	}
	if !fieldExists {
		return false
	}
	switch sliceVal := filterValue.(type) {
	case []string:
		return crud.CompareEqual(ids, sliceVal)
	case []any:
		return crud.CompareEqual(ids, sliceVal)
	default:
		return crud.ArrayContains(ids, filterValue)
	}
}
