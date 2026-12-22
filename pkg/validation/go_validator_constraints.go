package validation

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

func (gv *GoValidator) validatePropertyShapes(spec *objects.Spec, obj map[string]any, kind string, options *ValidationOptions, result *ValidationResult) {
	for fieldName, fieldDef := range spec.ResolvedFields {
		fieldMap, ok := fieldDef.(map[string]any)
		if !ok {
			continue
		}
		fieldValue, exists := obj[fieldName]
		fieldErrors, fieldWarnings := gv.validatePropertyShape(fieldName, fieldValue, fieldMap, exists, obj, options, kind)
		result.Errors = append(result.Errors, fieldErrors...)
		result.Warnings = append(result.Warnings, fieldWarnings...)
	}
}

// validatePropertyShape validates a property against its shape definition (SHACL-inspired)
//
//nolint:gocyclo // Function orchestrates multiple SHACL constraint validations; complexity reduced via helper methods
func (gv *GoValidator) validatePropertyShape(
	fieldName string,
	fieldValue any,
	fieldDef map[string]any,
	exists bool,
	_ map[string]any, // obj parameter is kept for API consistency
	options *ValidationOptions,
	kind string,
) ([]ValidationError, []ValidationWarning) {
	var errors []ValidationError
	var warnings []ValidationWarning

	validation, ok := ExtractValidationRules(fieldDef)
	if !ok {
		return errors, warnings
	}

	// SHACL minCount constraint (required field) - early return if missing
	if required, ok := validation["required"].(bool); ok && required {
		if err := gv.validateRequired(fieldName, fieldValue, exists); err != nil {
			errors = append(errors, *err)
			return errors, warnings // Skip other validations if required field is missing
		}
	}

	// If field doesn't exist and isn't required, skip validation
	if !exists || fieldValue == nil {
		return errors, warnings
	}

	// Validate each SHACL constraint
	if err := gv.validateDatatypeConstraint(fieldName, fieldValue, fieldDef); err != nil {
		errors = append(errors, *err)
	}

	if err, warn := gv.validatePatternConstraint(fieldName, fieldValue, validation, kind); err != nil || warn != nil {
		if err != nil {
			errors = append(errors, *err)
		}
		if warn != nil {
			warnings = append(warnings, *warn)
		}
	}

	// For status field, use lifecycle as source of truth when a lifecycle is defined for this kind.
	// This avoids duplicating status enums in object specs (single source of truth in lifecycle YAML).
	if fieldName == "status" && gv.lifecycleLoader != nil {
		allowed, lcErr := gv.lifecycleLoader.GetAllowedStatuses(kind)
		if lcErr == nil && len(allowed) > 0 {
			enumAny := make([]any, len(allowed))
			for i, s := range allowed {
				enumAny[i] = s
			}
			if enumErr := ValidateEnumField(fieldName, fieldValue, enumAny); enumErr != nil {
				enumErr.Rule = "in"
				errors = append(errors, *enumErr)
			}
		} else {
			if err := gv.validateEnumConstraint(fieldName, fieldValue, validation); err != nil {
				errors = append(errors, *err)
			}
		}
	} else {
		if err := gv.validateEnumConstraint(fieldName, fieldValue, validation); err != nil {
			errors = append(errors, *err)
		}
	}

	if err := gv.validateLengthConstraints(fieldName, fieldValue, validation); err != nil {
		errors = append(errors, *err)
	}

	// Only validate display_length if explicitly enabled (suppressed by default)
	if options.ValidateDisplayLength {
		if warn := gv.validateDisplayLength(fieldName, fieldValue, validation); warn != nil {
			warnings = append(warnings, *warn)
		}
	}

	if warn := gv.validateSemanticTypeConstraint(fieldName, fieldValue, fieldDef, options); warn != nil {
		warnings = append(warnings, *warn)
	}

	if refErr := gv.validateReferenceConstraint(fieldName, fieldValue, fieldDef); refErr != nil {
		errors = append(errors, *refErr)
	}

	return errors, warnings
}

// validateRequired validates the SHACL minCount constraint (required field)
// Uses shared ValidateRequiredField utility for consistency
// GoValidator checks empty collections (SHACL minCount behavior)
func (gv *GoValidator) validateRequired(fieldName string, fieldValue any, exists bool) *ValidationError {
	// Use shared utility with empty collection checking enabled (SHACL minCount)
	err := ValidateRequiredField(fieldName, fieldValue, exists, true)
	if err != nil {
		// Preserve debug message format for specific fields
		if fieldName == "category" || fieldName == "body" {
			err.Message = fmt.Sprintf("Field %s is required (minCount: 1) (exists: %v, value: %v, type: %T)", fieldName, exists, fieldValue, fieldValue)
		}
	}
	return err
}

// validateDatatypeConstraint validates the SHACL datatype constraint
func (gv *GoValidator) validateDatatypeConstraint(fieldName string, fieldValue any, fieldDef map[string]any) *ValidationError {
	fieldType, ok := fieldDef[objects.FieldKeyType].(string)
	if !ok {
		return nil
	}

	if gv.validateDatatype(fieldValue, fieldType) {
		return nil
	}

	return &ValidationError{
		Field:   fieldName,
		Message: fmt.Sprintf("Field %s has invalid datatype: expected %s, got %T", fieldName, fieldType, fieldValue),
		Rule:    "datatype",
	}
}

// validatePatternConstraint validates the SHACL pattern constraint
// For the 'id' field, uses IDValidator which leverages IDPrefixesConfig
// This allows configurable ID validation strategies per kind (e.g., account:username format)
func (gv *GoValidator) validatePatternConstraint(fieldName string, fieldValue any, validation map[string]any, kind string) (*ValidationError, *ValidationWarning) {
	pattern, strValue, ok := ExtractPatternAndString(fieldName, fieldValue, validation)
	if !ok {
		return nil, nil
	}

	// Optional fields: empty string is valid (e.g. last_run_at cleared for a test_case re-run)
	if required, _ := validation["required"].(bool); !required && strValue == emptyValue {
		return nil, nil
	}

	// Special handling for 'id' field: always use IDValidator which leverages IDPrefixesConfig
	// IDValidator has configurable validation strategies per kind (e.g., account uses account: prefix)
	// and is permissive for unknown kinds, making it the authoritative source for ID validation
	if fieldName == "id" {
		// Use injected IDValidator if available (for test isolation), otherwise fall back to global
		idValidator := gv.idValidator
		if idValidator == nil {
			idValidator = GetIDValidator()
		}
		valid, err := idValidator.ValidateID(strValue, kind)
		if err != nil {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("ID validation failed: %v", err),
				Rule:    "pattern",
			}, nil
		}
		if !valid {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("Field %s does not match ID pattern for kind %s", fieldName, kind),
				Rule:    "pattern",
			}, nil
		}
		// IDValidator passed - skip spec pattern validation (IDValidator is authoritative)
		return nil, nil
	}

	// Standard pattern validation for non-id fields
	matched, err := gv.validatePattern(strValue, pattern)
	if err != nil {
		return nil, &ValidationWarning{
			Field:   fieldName,
			Message: fmt.Sprintf("Invalid pattern in spec: %v", err),
			Rule:    "pattern",
		}
	}

	if matched {
		return nil, nil
	}

	return &ValidationError{
		Field:   fieldName,
		Message: fmt.Sprintf("Field %s does not match pattern %s", fieldName, pattern),
		Rule:    "pattern",
	}, nil
}

// validateEnumConstraint validates the SHACL in constraint (enum)
// Uses shared ValidateEnumField utility for consistency
func (gv *GoValidator) validateEnumConstraint(fieldName string, fieldValue any, validation map[string]any) *ValidationError {
	enumValues, ok := validation["enum"].([]any)
	if !ok || len(enumValues) == 0 {
		return nil // Skip validation if enum list is empty (indicates dynamic validation)
	}

	// Use shared utility for enum validation
	err := ValidateEnumField(fieldName, fieldValue, enumValues)
	if err != nil {
		// Update rule name to match SHACL convention
		err.Rule = "in"
	}
	return err
}

// validateLengthConstraints validates SHACL minLength/maxLength constraints
func (gv *GoValidator) validateLengthConstraints(fieldName string, fieldValue any, validation map[string]any) *ValidationError {
	// Validate minLength
	if minLength, ok := validation["min_length"].(int); ok {
		if err := gv.validateMinLength(fieldName, fieldValue, minLength); err != nil {
			return err
		}
	}

	// Validate maxLength
	if maxLength, ok := validation["max_length"].(int); ok {
		if err := gv.validateMaxLength(fieldName, fieldValue, maxLength); err != nil {
			return err
		}
	}

	return nil
}

// validateMinLength validates minimum length constraint for strings and arrays
func (gv *GoValidator) validateMinLength(fieldName string, fieldValue any, minLength int) *ValidationError {
	if strValue, ok := fieldValue.(string); ok {
		if len(strValue) < minLength {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("Field %s is too short: minimum length is %d", fieldName, minLength),
				Rule:    "minLength",
			}
		}
		return nil
	}

	val := reflect.ValueOf(fieldValue)
	if val.Kind() == reflect.Slice || val.Kind() == reflect.Array {
		if val.Len() < minLength {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("Field %s requires at least %d items, got %d", fieldName, minLength, val.Len()),
				Rule:    "minLength",
			}
		}
	}

	return nil
}

// validateMaxLength validates maximum length constraint for strings and arrays
func (gv *GoValidator) validateMaxLength(fieldName string, fieldValue any, maxLength int) *ValidationError {
	if strValue, ok := fieldValue.(string); ok {
		if len(strValue) > maxLength {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("Field %s is too long: maximum length is %d", fieldName, maxLength),
				Rule:    "maxLength",
			}
		}
		return nil
	}

	val := reflect.ValueOf(fieldValue)
	if val.Kind() == reflect.Slice || val.Kind() == reflect.Array {
		if val.Len() > maxLength {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("Field %s exceeds maximum of %d items, got %d", fieldName, maxLength, val.Len()),
				Rule:    "maxLength",
			}
		}
	}

	return nil
}

// validateDisplayLength validates display_length constraint (warns when values exceed display_length)
// Uses a default display_length of 50 if not specified in the spec
func (gv *GoValidator) validateDisplayLength(fieldName string, fieldValue any, validation map[string]any) *ValidationWarning {
	const defaultDisplayLength = 50 // Default display length when not specified in spec

	var displayLength int
	switch dl := validation["display_length"].(type) {
	case int:
		displayLength = dl
	case float64:
		// Handle YAML numbers parsed as float64
		displayLength = int(dl)
	default:
		// Use default when display_length is not specified
		displayLength = defaultDisplayLength
	}

	strValue, ok := fieldValue.(string)
	if !ok {
		return nil
	}

	if len(strValue) <= displayLength {
		return nil
	}

	return &ValidationWarning{
		Field:   fieldName,
		Message: fmt.Sprintf("Field %s value length (%d) exceeds display_length constraint (%d) - may be truncated in table displays", fieldName, len(strValue), displayLength),
		Rule:    "display_length",
	}
}

// validateSemanticTypeConstraint validates semantic type if enabled
func (gv *GoValidator) validateSemanticTypeConstraint(fieldName string, fieldValue any, fieldDef map[string]any, options *ValidationOptions) *ValidationWarning {
	if !options.ValidateSemanticTypes {
		return nil
	}

	semanticType, ok := fieldDef["semantic_type"].(string)
	if !ok {
		return nil
	}

	// Optional fields: nil or empty string means unset, not invalid (except reference fields where empty string is strictly rejected).
	if fieldValue == nil {
		if !IsFieldRequired(fieldDef) {
			return nil
		}
	}
	if str, ok := fieldValue.(string); ok && strings.TrimSpace(str) == emptyValue {
		if semanticType != "reference" && !isReferenceFieldInfo(fieldName, fieldDef) && !IsFieldRequired(fieldDef) {
			return nil
		}
	}

	fieldType, _ := fieldDef[objects.FieldKeyType].(string)
	val := reflect.ValueOf(fieldValue)
	isListValue := val.Kind() == reflect.Slice || val.Kind() == reflect.Array

	// If value is a list, validate each item; otherwise validate the value itself
	var validationType string
	if isListValue || fieldType == "list" {
		validationType = "list"
	} else {
		validationType = fieldType
	}

	if err := gv.validateSemanticType(fieldName, fieldValue, semanticType, validationType); err != nil {
		return &ValidationWarning{
			Field:   fieldName,
			Message: fmt.Sprintf("Semantic type validation: %v", err),
			Rule:    "semantic_type",
		}
	}

	return nil
}

// validateDatatype validates a value against a datatype (SHACL datatype constraint)
// Delegates to the shared ValidateType function for consistency
func (gv *GoValidator) validateDatatype(value any, datatype string) bool {
	return ValidateType(value, datatype)
}

// validatePattern validates a string against a regex pattern (SHACL pattern constraint)
func (gv *GoValidator) validatePattern(value, pattern string) (bool, error) {
	re, err := GetCachedRegexp(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(value), nil
}

// validateIn validates a value is in the allowed set (SHACL in constraint)
func (gv *GoValidator) validateIn(value any, allowedValues []any) bool {
	for _, allowed := range allowedValues {
		if reflect.DeepEqual(value, allowed) {
			return true
		}
		// Handle string case-insensitive comparison
		if strValue, ok := value.(string); ok {
			if enumStr, ok := allowed.(string); ok {
				if strings.EqualFold(strValue, enumStr) {
					return true
				}
			}
		}
	}
	return false
}

// validateSemanticType validates a value against its semantic type
// fieldType is the type of the field (e.g., "list", "string") to determine if we validate items or the value itself
func (gv *GoValidator) validateSemanticType(fieldName string, value any, semanticType, fieldType string) error {
	// If field is a list, validate each item in the list against the semantic type
	if fieldType == "list" {
		val := reflect.ValueOf(value)
		if val.Kind() != reflect.Slice && val.Kind() != reflect.Array {
			// Not a list - this is a type validation issue, not semantic type
			return nil
		}

		// Validate each item in the list (skip if list is empty - that's handled by min_length/required)
		if val.Len() == 0 {
			return nil // Empty list - validation handled by required/min_length checks
		}

		for i := 0; i < val.Len(); i++ {
			item := val.Index(i).Interface()
			if err := gv.validateSemanticTypeItem(fieldName, item, semanticType); err != nil {
				return errfmt.Errorf("item %d: %w", i, err)
			}
		}
		return nil
	}

	// For non-list fields, validate the value itself
	return gv.validateSemanticTypeItem(fieldName, value, semanticType)
}

// validateSemanticTypeItem validates a single value/item against a semantic type
// Uses the ontology registry for formal ontology-based validation
func (gv *GoValidator) validateSemanticTypeItem(_ string, value any, semanticType string) error {
	// Use ontology registry for validation
	registry := GetGlobalOntologyRegistry()
	if err := registry.ValidateSemanticType(value, semanticType); err != nil {
		return errfmt.Newf("ontology validation failed").Wrap(err)
	}

	return nil
}

// isReferenceFieldInfo determines if a field represents an ontological reference.
func isReferenceFieldInfo(fieldName string, fieldDef map[string]any) bool {
	if fieldDef != nil {
		if st, _ := fieldDef["semantic_type"].(string); st == "reference" {
			return true
		}
		if t, _ := fieldDef[objects.FieldKeyType].(string); t == "reference" {
			return true
		}
		if traits, ok := fieldDef["traits"].([]any); ok {
			for _, tr := range traits {
				if trStr, ok := tr.(string); ok && trStr == "field_reference_group" {
					return true
				}
			}
		}
	}
	if strings.HasSuffix(fieldName, "_ref") || strings.HasSuffix(fieldName, "_refs") {
		return true
	}
	if (strings.HasSuffix(fieldName, "_id") || strings.HasSuffix(fieldName, "_ids")) &&
		fieldName != "id" && fieldName != "namespace_id" {
		return true
	}
	return false
}

// validateReferenceConstraint strictly rejects empty string literals in reference fields
// (both scalar reference fields and slice/array reference entries), preventing downstream
// CAS corrupted draft states (GH-944).
func (gv *GoValidator) validateReferenceConstraint(fieldName string, fieldValue any, fieldDef map[string]any) *ValidationError {
	return validateReferenceConstraintValue(fieldName, fieldValue, fieldDef)
}

func validateReferenceConstraintValue(fieldName string, fieldValue any, fieldDef map[string]any) *ValidationError {
	if !isReferenceFieldInfo(fieldName, fieldDef) {
		return nil
	}
	if fieldValue == nil {
		return nil
	}
	if str, ok := fieldValue.(string); ok {
		if strings.TrimSpace(str) == emptyValue {
			return &ValidationError{
				Field:   fieldName,
				Message: fmt.Sprintf("reference field %q cannot be an empty string", fieldName),
				Rule:    "reference_not_empty",
			}
		}
		return nil
	}
	val := reflect.ValueOf(fieldValue)
	if val.Kind() == reflect.Slice || val.Kind() == reflect.Array {
		for i := 0; i < val.Len(); i++ {
			item := val.Index(i).Interface()
			if item == nil {
				return &ValidationError{
					Field:   fieldName,
					Message: fmt.Sprintf("reference field %q contains nil reference entry at index %d", fieldName, i),
					Rule:    "reference_not_empty",
				}
			}
			if str, ok := item.(string); ok && strings.TrimSpace(str) == emptyValue {
				return &ValidationError{
					Field:   fieldName,
					Message: fmt.Sprintf("reference field %q contains empty string reference entry at index %d", fieldName, i),
					Rule:    "reference_not_empty",
				}
			}
		}
	}
	return nil
}

// validateChecksum validates the SHA-256 checksum of the object content (excluding the checksum field itself)
func (gv *GoValidator) validateChecksum(obj map[string]any) *ValidationError {
	checksum, ok := obj["sha256_checksum"].(string)
	if !ok || checksum == "" {
		return nil
	}

	clone := make(map[string]any)
	for k, v := range obj {
		if k != "sha256_checksum" {
			clone[k] = v
		}
	}

	data, err := json.Marshal(clone)
	if err != nil {
		return &ValidationError{
			Field:   "sha256_checksum",
			Message: "failed to marshal object for checksum validation",
			Rule:    "checksum",
		}
	}

	hash := sha256.Sum256(data)
	computed := fmt.Sprintf("%x", hash)

	if computed != checksum {
		return &ValidationError{
			Field:   "sha256_checksum",
			Message: fmt.Sprintf("checksum mismatch: expected %s, got %s", checksum, computed),
			Rule:    "checksum",
		}
	}

	return nil
}

func isStandardMetadataField(key string) bool {
	switch key {
	case objects.FieldKeyID,
		objects.FieldKeyKind,
		objects.FieldKeySchemaVersion,
		objects.FieldKeyCreatedAt,
		objects.FieldKeyCreatedBy,
		objects.FieldKeyUpdatedAt,
		objects.FieldKeyUpdatedBy,
		objects.FieldKeyNamespaceID,
		"version_context",
		"cas_address",
		"hash",
		// Storage writes the provenance block on every created object, including
		// kinds whose specification does not declare it, such as kind_synonym.
		objects.FieldKeyProvenance:
		return true
	default:
		return false
	}
}

// stripEmptyUnknownFieldResidue deletes empty values for keys absent from
// ResolvedFields (and not composition-allowed). Mutates obj in place so persist
// paths do not re-write template residue that StrictMode would otherwise reject.
func stripEmptyUnknownFieldResidue(kind string, obj map[string]any, spec *objects.Spec) {
	if spec == nil || spec.ResolvedFields == nil || obj == nil {
		return
	}
	for key, val := range obj {
		if key != objects.FieldKeyEpicRefs {
			continue
		}
		if isStandardMetadataField(key) {
			continue
		}
		if _, ok := spec.ResolvedFields[key]; ok {
			continue
		}
		if objects.IsCompositionFieldAllowed(kind, key, spec) {
			continue
		}
		if isEmptyUnknownFieldResidue(val) {
			delete(obj, key)
		}
	}
}

func isEmptyUnknownFieldResidue(val any) bool {
	if val == nil || val == "<UNSET>" {
		return true
	}
	if reflect.TypeOf(val).Name() == "fieldUnsetMarker" {
		return true
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		rv := reflect.ValueOf(val)
		switch rv.Kind() {
		case reflect.Slice, reflect.Map:
			return rv.Len() == 0
		default:
			return false
		}
	}
}

func (gv *GoValidator) validateUnknownFields(kind string, obj map[string]any, spec *objects.Spec) []ValidationError {
	return gv.validateUnknownFieldsWithOptions(kind, obj, spec, nil)
}

func (gv *GoValidator) validateUnknownFieldsWithOptions(kind string, obj map[string]any, spec *objects.Spec, options *ValidationOptions) []ValidationError {
	if spec == nil || spec.ResolvedFields == nil {
		return nil
	}
	if options != nil && options.RelaxedUnknownFields {
		return nil
	}

	var modifiedMap map[string]bool
	if options != nil && len(options.ModifiedFields) > 0 {
		modifiedMap = make(map[string]bool, len(options.ModifiedFields))
		for _, f := range options.ModifiedFields {
			modifiedMap[f] = true
		}
	}

	var errs []ValidationError
	for key, val := range obj {
		if isStandardMetadataField(key) {
			continue
		}
		if val == nil || val == "<UNSET>" || reflect.TypeOf(val).Name() == "fieldUnsetMarker" {
			continue
		}
		// If scoped to modified fields, ignore legacy unknown fields that were untouched.
		if modifiedMap != nil && !modifiedMap[key] {
			continue
		}
		// Empty template residue must not fail StrictMode (parity with stripEmptyUnknownFieldResidue).
		if isEmptyUnknownFieldResidue(val) {
			continue
		}
		if _, ok := spec.ResolvedFields[key]; !ok {
			if objects.IsCompositionFieldAllowed(kind, key, spec) {
				continue
			}
			errs = append(errs, ValidationError{
				Field:   key,
				Message: fmt.Sprintf("unknown field %q for kind %s (strict mode)", key, kind),
				Rule:    "unknown_field",
			})
		}
	}
	sort.Slice(errs, func(i, j int) bool { return errs[i].Field < errs[j].Field })
	return errs
}

func validateDuplicateRefs(obj map[string]any) []ValidationError {
	seenInField := make(map[string]map[string]bool)
	refOccurrences := make(map[string]string)
	var errs []ValidationError

	var keys []string
	for k := range obj {
		if strings.HasSuffix(k, "_refs") || strings.HasSuffix(k, "_ref") || k == "dependencies" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	for _, k := range keys {
		v := obj[k]
		seenInField[k] = make(map[string]bool)
		for _, targetID := range stringRefsList(v) {
			targetID = strings.TrimSpace(targetID)
			if targetID == "" {
				continue
			}
			if seenInField[k][targetID] {
				errs = append(errs, ValidationError{
					Field:   k,
					Message: fmt.Sprintf("duplicate reference %q within %s", targetID, k),
					Rule:    "duplicate_reference",
				})
				continue
			}
			seenInField[k][targetID] = true

			if firstField, ok := refOccurrences[targetID]; ok {
				if (firstField == objects.FieldKeyRequirementRefs && k == objects.FieldKeyRelatedObjectRefs) ||
					(firstField == objects.FieldKeyRelatedObjectRefs && k == objects.FieldKeyRequirementRefs) {
					// Accept requirement_refs as a valid alias for related_object_refs without flagging intra-object duplicate
					continue
				}
				errs = append(errs, ValidationError{
					Field:   k,
					Message: fmt.Sprintf("duplicate reference %q: target ID appears in both %s and %s", targetID, firstField, k),
					Rule:    "intra_object_duplicate_ref",
				})
			} else {
				refOccurrences[targetID] = k
			}
		}
	}
	return errs
}

func stringRefsList(value any) []string {
	switch refs := value.(type) {
	case string:
		if refs == "" {
			return nil
		}
		return []string{refs}
	case []string:
		return refs
	case []any:
		out := make([]string, 0, len(refs))
		for _, ref := range refs {
			if s, ok := ref.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
