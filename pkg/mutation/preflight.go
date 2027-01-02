package mutation

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

var defaultMutationIDPattern = regexp.MustCompile(`^[a-zA-Z0-9]+(-[a-zA-Z0-9_-]+)+$`)

// SchemaViolation details a specific schema or constraint violation.
type SchemaViolation struct {
	FieldPath         string `json:"field_path"`
	FailingConstraint string `json:"failing_constraint"`
	Expected          string `json:"expected"`
	Actual            string `json:"actual"`
	Remediation       string `json:"remediation"`
}

// PreflightDiagnosticReceipt captures the preflight validation results for a mutation.
type PreflightDiagnosticReceipt struct {
	Valid       bool              `json:"valid"`
	Disposition string            `json:"disposition"` // "accepted", "rejected_failclosed", "quarantined"
	TargetKind  string            `json:"target_kind"`
	TargetID    string            `json:"target_id,omitempty"`
	Violations  []SchemaViolation `json:"violations"`
}

// PreflightBatchReceipt aggregates preflight diagnostics for a batch of mutations.
type PreflightBatchReceipt struct {
	Total        int                           `json:"total"`
	ValidCount   int                           `json:"valid_count"`
	InvalidCount int                           `json:"invalid_count"`
	AllValid     bool                          `json:"all_valid"`
	Receipts     []*PreflightDiagnosticReceipt `json:"receipts"`
}

// PreflightValidator defines the contract for in-memory pre-persistence schema and invariant validation.
type PreflightValidator interface {
	Validate(ctx context.Context, mut *Mutation) (*PreflightDiagnosticReceipt, error)
	ValidateBatch(ctx context.Context, muts []Mutation) (*PreflightBatchReceipt, error)
}

// StatusResolverFunc resolves the current status of an object by its ID.
type StatusResolverFunc func(ctx context.Context, id string) (string, bool)

// DefaultPreflightValidator evaluates candidate mutations in-memory without initiating disk writes.
type DefaultPreflightValidator struct {
	validActions       map[Action]bool
	validSafetyClasses map[SafetyClass]bool
	validPriorityTiers map[string]bool
	validStatuses      map[string]bool
	systemFields       map[string]bool
	idPattern          *regexp.Regexp
	idValidator        *validation.IDValidator
	specLoader         *objects.SpecLoader
	lifecycleLoader    *objects.LifecycleLoader
	statusResolver     StatusResolverFunc
}

// NewDefaultPreflightValidator creates a configured preflight validator with kernel schema invariants.
func NewDefaultPreflightValidator() *DefaultPreflightValidator {
	return &DefaultPreflightValidator{
		validActions: map[Action]bool{
			ActionCreateNode: true,
			ActionUpdateNode: true,
			ActionAddEdge:    true,
			ActionRemoveEdge: true,
		},
		validSafetyClasses: map[SafetyClass]bool{
			SafetyRead:        true,
			SafetyWrite:       true,
			SafetyDestructive: true,
			SafetyHilRequired: true,
		},
		validPriorityTiers: map[string]bool{
			"P0": true, "P1": true, "P2": true, "P3": true, "P4": true, "P5": true,
		},
		validStatuses: map[string]bool{
			"originated":  true,
			"conceptual":  true,
			"grooming":    true,
			"draft":       true,
			"planned":     true,
			"testing":     true,
			"in_progress": true,
			"validated":   true,
			"complete":    true,
			"active":      true,
			"archived":    true,
			"paused":      true,
			"blocked":     true,
			"cancelled":   true,
		},
		systemFields: map[string]bool{
			"created_at":      true,
			"created_by":      true,
			"updated_at":      true,
			"updated_by":      true,
			"archived_at":     true,
			"archived_by":     true,
			"status_history":  true,
			"provenance":      true,
			"change_log":      true,
			"version":         true,
			"schema_version":  true,
			"schema_ref":      true,
			"namespace_id":    true,
			"version_context": true,
			"cas_address":     true,
			"hash":            true,
		},
		idPattern:       defaultMutationIDPattern,
		idValidator:     validation.NewIDValidator(""),
		specLoader:      objects.GetGlobalSpecLoader(),
		lifecycleLoader: objects.GetGlobalLifecycleLoader(),
	}
}

// WithStatusResolver sets a status resolver function for inspecting existing object state.
func (v *DefaultPreflightValidator) WithStatusResolver(fn StatusResolverFunc) *DefaultPreflightValidator {
	if v == nil {
		return nil
	}
	v.statusResolver = fn
	return v
}

// WithSpecLoader sets the spec loader used for schema constraint evaluation.
func (v *DefaultPreflightValidator) WithSpecLoader(sl *objects.SpecLoader) *DefaultPreflightValidator {
	if v == nil {
		return nil
	}
	v.specLoader = sl
	return v
}

// WithLifecycleLoader sets the lifecycle loader used for transition evaluation.
func (v *DefaultPreflightValidator) WithLifecycleLoader(ll *objects.LifecycleLoader) *DefaultPreflightValidator {
	if v == nil {
		return nil
	}
	v.lifecycleLoader = ll
	return v
}

// WithIDValidator sets the ID validator used for kind-aware ID format validation.
func (v *DefaultPreflightValidator) WithIDValidator(iv *validation.IDValidator) *DefaultPreflightValidator {
	if v == nil {
		return nil
	}
	v.idValidator = iv
	return v
}

const (
	minMutationDescriptionLength = 10
	maxMutationStringFieldBytes  = 512 << 10 // 512 KiB per field to stay well within WAL line cap
)

// isSafeRefID checks that a reference string is a valid object ID with no path
// traversal or directory separator characters (#1971).
func (v *DefaultPreflightValidator) isSafeRefID(s string) bool {
	if s == "" || strings.Contains(s, "..") || strings.ContainsAny(s, `/\`) {
		return false
	}
	return v.idPattern.MatchString(s)
}

// Validate evaluates an individual mutation entirely in-memory.
func (v *DefaultPreflightValidator) Validate(ctx context.Context, mut *Mutation) (*PreflightDiagnosticReceipt, error) {
	if v == nil {
		return nil, fmt.Errorf("nil DefaultPreflightValidator")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if mut == nil {
		return &PreflightDiagnosticReceipt{
			Valid:       false,
			Disposition: "rejected_failclosed",
			Violations: []SchemaViolation{
				{
					FieldPath:         "mutation",
					FailingConstraint: "non_null",
					Expected:          "non-nil mutation object",
					Actual:            "nil",
					Remediation:       "Provide a populated Mutation object",
				},
			},
		}, nil
	}

	receipt := &PreflightDiagnosticReceipt{
		Valid:       true,
		Disposition: "accepted",
		TargetKind:  mut.TargetKind,
		TargetID:    mut.TargetID,
		Violations:  make([]SchemaViolation, 0),
	}

	v.validateEnvelope(mut, receipt)
	if mut.Fields != nil {
		v.validateFields(ctx, mut, receipt)
	}
	if len(mut.AppendFields) > 0 {
		v.validateRefPatchFields(ctx, "append_fields", mut.AppendFields, receipt)
	}
	if len(mut.RemoveFields) > 0 {
		v.validateRefPatchFields(ctx, "remove_fields", mut.RemoveFields, receipt)
	}

	// Fail-closed disposition logic
	if len(receipt.Violations) > 0 {
		receipt.Valid = false
		receipt.Disposition = "rejected_failclosed"
	}

	return receipt, nil
}

func (v *DefaultPreflightValidator) validateEnvelope(mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	// 1. Validate Action
	if mut.Action == "" {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "action",
			FailingConstraint: "mandatory_field",
			Expected:          "one of: [create_node, update_node, add_edge, remove_edge]",
			Actual:            "empty",
			Remediation:       "Specify a valid mutation action (create_node, update_node, etc.)",
		})
	} else if !v.validActions[mut.Action] {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "action",
			FailingConstraint: "enum_membership",
			Expected:          "one of: [create_node, update_node, add_edge, remove_edge]",
			Actual:            string(mut.Action),
			Remediation:       "Use a standard kernel action constant",
		})
	}

	// 2. Validate TargetKind
	if strings.TrimSpace(mut.TargetKind) == "" {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "target_kind",
			FailingConstraint: "mandatory_field",
			Expected:          "non-empty kernel kind identifier",
			Actual:            "empty",
			Remediation:       "Specify target_kind (e.g. backlog_item, criteria, test_case, goal)",
		})
	}

	// 3. Validate TargetID format
	v.validateTargetID(mut, receipt)

	// 4. Validate SafetyClass if present
	if mut.SafetyClass != "" && !v.validSafetyClasses[mut.SafetyClass] {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "safety_class",
			FailingConstraint: "enum_membership",
			Expected:          "one of: [read, write, destructive, hil_required]",
			Actual:            string(mut.SafetyClass),
			Remediation:       "Use a valid safety class constant or leave unset for default",
		})
	}
}

func (v *DefaultPreflightValidator) validateTargetID(mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	if mut.TargetID == "" {
		return
	}
	if !v.idPattern.MatchString(mut.TargetID) {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "target_id",
			FailingConstraint: "id_pattern_mismatch",
			Expected:          "formatted identifier conforming to KIND-XXXX or PREFIX-XXXX pattern",
			Actual:            mut.TargetID,
			Remediation:       "Ensure target_id follows standard hyphenated prefix format (e.g. BLI-1001)",
		})
		return
	}
	if mut.Action != ActionCreateNode && mut.Action != ActionUpdateNode {
		return
	}
	normalizedKind := normalizeMutationKind(mut.TargetKind)
	if v.idValidator == nil || normalizedKind == "" {
		return
	}
	valid, err := v.idValidator.ValidateID(mut.TargetID, normalizedKind)
	if err == nil && valid {
		return
	}
	expected := formatExpectedIDPrefixes(v.idValidator.GetValidPrefixes(normalizedKind))
	msg := formatInvalidIDFormatMessage(normalizedKind, mut.TargetID, expected, err)
	receipt.Violations = append(receipt.Violations, SchemaViolation{
		FieldPath:         "target_id",
		FailingConstraint: "id_pattern_mismatch",
		Expected:          expected,
		Actual:            mut.TargetID,
		Remediation:       msg,
	})
}

func formatExpectedIDPrefixes(prefixes []string) string {
	if len(prefixes) == 1 {
		return prefixes[0] + "<suffix>"
	}
	if len(prefixes) > 1 {
		return strings.Join(prefixes, ", ")
	}
	return "valid kernel ID prefix"
}

func formatInvalidIDFormatMessage(kind, id, expected string, err error) string {
	if err != nil {
		return fmt.Sprintf("invalid ID format for kind %s: %s (%v)", kind, id, err)
	}
	if expected != "" && expected != "valid kernel ID prefix" {
		return fmt.Sprintf("invalid ID format for kind %s: %s (expected %s)", kind, id, expected)
	}
	return fmt.Sprintf("invalid ID format for kind %s: %s", kind, id)
}

func (v *DefaultPreflightValidator) validateFields(ctx context.Context, mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	v.validateSystemFields(ctx, mut.Fields, receipt)
	v.validatePriorityTier(mut.Fields, receipt)
	v.validateStatusAndTransition(ctx, mut, receipt)
	v.validateSpecFieldRestrictions(mut, receipt)
	v.validateTitleField(mut, receipt)
	v.validateFieldSizesAndRefs(mut.Fields, receipt)
}

func sortedFieldKeys(fields map[string]any) []string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (v *DefaultPreflightValidator) validateRefPatchFields(ctx context.Context, prefix string, fields map[string]any, receipt *PreflightDiagnosticReceipt) {
	v.validateSystemFields(ctx, fields, receipt)
	for _, fName := range sortedFieldKeys(fields) {
		fVal := fields[fName]
		if !strings.HasSuffix(fName, "_refs") {
			receipt.Violations = append(receipt.Violations, SchemaViolation{
				FieldPath:         prefix + "." + fName,
				FailingConstraint: "invalid_field_target",
				Expected:          "array reference field ending in _refs",
				Actual:            fName,
				Remediation:       fmt.Sprintf("APPEND/REMOVE only supports reference array fields (*_refs), got %q", fName),
			})
			continue
		}
		v.validateArrayRefField(fName, fVal, receipt)
	}
}

func (v *DefaultPreflightValidator) validateSystemFields(ctx context.Context, fields map[string]any, receipt *PreflightDiagnosticReceipt) {
	if pkgctx.IsLifecycleBreakGlass(ctx) {
		return
	}
	for _, fName := range sortedFieldKeys(fields) {
		fVal := fields[fName]
		if fName == "id" || fName == "kind" {
			continue
		}
		if !v.isSystemManagedField(fName) {
			continue
		}
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "system_managed_field",
			Expected:          "field value must be computed by system runtime; manual modification forbidden without break-glass",
			Actual:            fmt.Sprintf("%v", fVal),
			Remediation:       fmt.Sprintf("Remove system-managed field %q from mutation payload or use --break-glass with justification", fName),
		})
	}
}

func (v *DefaultPreflightValidator) isSystemManagedField(fName string) bool {
	if v.systemFields[fName] {
		return true
	}
	if reg := objects.GetGlobalSystemFieldsRegistry(); reg != nil {
		if isRegSys, err := reg.IsSystemGeneratedField(fName); err == nil && isRegSys {
			return true
		}
	}
	return false
}

func (v *DefaultPreflightValidator) validatePriorityTier(fields map[string]any, receipt *PreflightDiagnosticReceipt) {
	ptVal, hasPT := fields["priority_tier"]
	if !hasPT {
		return
	}
	ptStr, ok := ptVal.(string)
	if !ok {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.priority_tier",
			FailingConstraint: "type_mismatch",
			Expected:          "string",
			Actual:            fmt.Sprintf("%T", ptVal),
			Remediation:       "Wrap priority_tier in quotes as a string",
		})
		return
	}
	if !v.validPriorityTiers[ptStr] {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.priority_tier",
			FailingConstraint: "enum_membership",
			Expected:          "one of: [P0, P1, P2, P3, P4, P5]",
			Actual:            ptStr,
			Remediation:       "Set priority_tier to a valid canonical tier (P0 through P5)",
		})
	}
}

func (v *DefaultPreflightValidator) isStatusValidForKind(targetKind, statusStr string) bool {
	if v.lifecycleLoader != nil && targetKind != "" {
		if sv, err := v.lifecycleLoader.IsValidStatus(targetKind, statusStr); err == nil {
			return sv
		}
	}
	return v.validStatuses[statusStr]
}

func (v *DefaultPreflightValidator) validateStatusAndTransition(ctx context.Context, mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	statusVal, hasStatus := mut.Fields["status"]
	if !hasStatus {
		return
	}
	statusStr, ok := statusVal.(string)
	if !ok {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.status",
			FailingConstraint: "type_mismatch",
			Expected:          "string",
			Actual:            fmt.Sprintf("%T", statusVal),
			Remediation:       "Status must be a string",
		})
		return
	}
	if !v.isStatusValidForKind(mut.TargetKind, statusStr) {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.status",
			FailingConstraint: "enum_membership",
			Expected:          fmt.Sprintf("valid lifecycle status for %s", mut.TargetKind),
			Actual:            statusStr,
			Remediation:       fmt.Sprintf("Use an authorized lifecycle status string for %s", mut.TargetKind),
		})
		return
	}
	if pkgctx.IsLifecycleBreakGlass(ctx) {
		return
	}
	v.validateStatusLifecycleTransition(ctx, mut, statusStr, receipt)
}

type txStatusOverlayContextKey struct{}

func withTxStatusOverlay(ctx context.Context, overlay map[string]string) context.Context {
	return context.WithValue(ctx, txStatusOverlayContextKey{}, overlay)
}

func txStatusOverlayFromContext(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	overlay, _ := ctx.Value(txStatusOverlayContextKey{}).(map[string]string)
	return overlay
}

func (v *DefaultPreflightValidator) validateStatusLifecycleTransition(ctx context.Context, mut *Mutation, statusStr string, receipt *PreflightDiagnosticReceipt) {
	if mut.Action == ActionUpdateNode && mut.TargetID != "" {
		overlay := txStatusOverlayFromContext(ctx)
		var oldStatus string
		if overlay != nil {
			if s, ok := overlay[mut.TargetID]; ok {
				oldStatus = s
			}
		}
		if oldStatus == "" && v.statusResolver != nil {
			if s, found := v.statusResolver(ctx, mut.TargetID); found {
				oldStatus = s
			}
		}
		if oldStatus == "" || oldStatus == statusStr || v.lifecycleLoader == nil {
			if overlay != nil {
				overlay[mut.TargetID] = statusStr
			}
			return
		}
		validTrans, transErr := v.lifecycleLoader.IsValidTransition(mut.TargetKind, oldStatus, statusStr)
		if transErr == nil && validTrans {
			if overlay != nil {
				overlay[mut.TargetID] = statusStr
			}
			return
		}
		allowedTargets, err := v.lifecycleLoader.GetAllowedTransitions(mut.TargetKind, oldStatus)
		if err != nil {
			logging.LogSwallowedError(err)
		}
		allowedDesc := "none"
		if len(allowedTargets) > 0 {
			allowedDesc = strings.Join(allowedTargets, ", ")
		}
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.status",
			FailingConstraint: "invalid_lifecycle_transition",
			Expected:          fmt.Sprintf("valid lifecycle transition from %q (allowed targets: [%s])", oldStatus, allowedDesc),
			Actual:            statusStr,
			Remediation:       fmt.Sprintf("Status cannot transition directly from %q to %q for %s without break-glass authorization; allowed targets from %q are: [%s]", oldStatus, statusStr, mut.TargetKind, oldStatus, allowedDesc),
		})
		return
	}
	if mut.Action == ActionCreateNode && v.lifecycleLoader != nil {
		if isTerm, err := v.lifecycleLoader.IsTerminalStatusForKind(mut.TargetKind, statusStr); err == nil && isTerm {
			receipt.Violations = append(receipt.Violations, SchemaViolation{
				FieldPath:         "fields.status",
				FailingConstraint: "invalid_lifecycle_transition",
				Expected:          "non-terminal status upon object creation",
				Actual:            statusStr,
				Remediation:       "Newly created objects cannot start in a terminal status without break-glass authorization",
			})
		}
	}
}

func (v *DefaultPreflightValidator) loadSpecForKind(targetKind string) *objects.Spec {
	if v.specLoader != nil {
		spec, err := v.specLoader.LoadSpecWithInheritance(targetKind + ".yaml")
		if err != nil {
			logging.LogSwallowedError(err)
		}
		if spec != nil {
			return spec
		}
	}
	if globalLoader := objects.GetGlobalSpecLoader(); globalLoader != nil {
		spec, err := globalLoader.LoadSpecWithInheritance(targetKind + ".yaml")
		if err != nil {
			logging.LogSwallowedError(err)
		}
		return spec
	}
	return nil
}

func (v *DefaultPreflightValidator) validateSpecFieldRestrictions(mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	if mut.TargetKind == "" {
		return
	}
	spec := v.loadSpecForKind(mut.TargetKind)
	for fName, fVal := range mut.Fields {
		if fName == "status" || fName == "priority_tier" || fName == "title" {
			continue
		}
		restr := objects.ExtractFieldRestrictions(spec, mut.TargetKind, fName)
		if restr == nil {
			continue
		}
		validateRestrictedEnum(fName, fVal, restr, receipt)
		validateRestrictedPattern(fName, fVal, restr, receipt)
		validateRestrictedRange(fName, fVal, restr, receipt)
	}
}

func validateRestrictedEnum(fName string, fVal any, restr *objects.FieldValueRestriction, receipt *PreflightDiagnosticReceipt) {
	if len(restr.EnumValues) == 0 {
		return
	}
	valStr := fmt.Sprintf("%v", fVal)
	for _, allowed := range restr.EnumValues {
		if valStr == allowed {
			return
		}
	}
	receipt.Violations = append(receipt.Violations, SchemaViolation{
		FieldPath:         "fields." + fName,
		FailingConstraint: "enum_membership",
		Expected:          fmt.Sprintf("one of: [%s]", strings.Join(restr.EnumValues, ", ")),
		Actual:            valStr,
		Remediation:       fmt.Sprintf("Set %s to one of the authorized spec enum values: %s", fName, strings.Join(restr.EnumValues, ", ")),
	})
}

func validateRestrictedPattern(fName string, fVal any, restr *objects.FieldValueRestriction, receipt *PreflightDiagnosticReceipt) {
	if restr.PatternRegexp == nil {
		return
	}
	matchVal := func(val any) bool {
		return restr.PatternRegexp.MatchString(fmt.Sprintf("%v", val))
	}
	var mismatched bool
	var actualStr string
	switch typed := fVal.(type) {
	case []any:
		for _, item := range typed {
			if !matchVal(item) {
				mismatched = true
				actualStr = fmt.Sprintf("%v", item)
				break
			}
		}
	case []string:
		for _, item := range typed {
			if !restr.PatternRegexp.MatchString(item) {
				mismatched = true
				actualStr = item
				break
			}
		}
	default:
		actualStr = fmt.Sprintf("%v", fVal)
		mismatched = !restr.PatternRegexp.MatchString(actualStr)
	}
	if mismatched {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "pattern_mismatch",
			Expected:          fmt.Sprintf("value matching pattern %s", restr.Pattern),
			Actual:            actualStr,
			Remediation:       fmt.Sprintf("Format %s to match pattern %s", fName, restr.Pattern),
		})
	}
}

func validateRestrictedRange(fName string, fVal any, restr *objects.FieldValueRestriction, receipt *PreflightDiagnosticReceipt) {
	if !restr.HasMin && !restr.HasMax {
		return
	}
	num, ok := objects.ParseNumericValue(fVal)
	if !ok {
		return
	}
	if restr.HasMin && num < restr.Min {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "range_violation",
			Expected:          fmt.Sprintf("value >= %v", restr.Min),
			Actual:            fmt.Sprintf("%v", num),
			Remediation:       fmt.Sprintf("Ensure %s is at least %v", fName, restr.Min),
		})
	}
	if restr.HasMax && num > restr.Max {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "range_violation",
			Expected:          fmt.Sprintf("value <= %v", restr.Max),
			Actual:            fmt.Sprintf("%v", num),
			Remediation:       fmt.Sprintf("Ensure %s is at most %v", fName, restr.Max),
		})
	}
}

func (v *DefaultPreflightValidator) validateTitleField(mut *Mutation, receipt *PreflightDiagnosticReceipt) {
	if titleVal, hasTitle := mut.Fields["title"]; hasTitle {
		if _, ok := titleVal.(string); !ok {
			receipt.Violations = append(receipt.Violations, SchemaViolation{
				FieldPath:         "fields.title",
				FailingConstraint: "type_mismatch",
				Expected:          "string",
				Actual:            fmt.Sprintf("%T", titleVal),
				Remediation:       "Ensure title is a string type",
			})
		}
		return
	}
	if mut.Action == ActionCreateNode && (mut.TargetKind == "backlog_item" || mut.TargetKind == "test_case" || mut.TargetKind == "goal") {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.title",
			FailingConstraint: "mandatory_field",
			Expected:          "non-empty title string for node creation",
			Actual:            "missing",
			Remediation:       "Provide a descriptive title for the newly created entity",
		})
	}
}

func (v *DefaultPreflightValidator) validateFieldSizesAndRefs(fields map[string]any, receipt *PreflightDiagnosticReceipt) {
	for fName, fVal := range fields {
		if strVal, ok := fVal.(string); ok {
			validateStringFieldBounds(fName, strVal, receipt)
		}
		if strings.HasSuffix(fName, "_refs") {
			v.validateArrayRefField(fName, fVal, receipt)
			continue
		}
		if strings.HasSuffix(fName, "_ref") && fName != "branch_ref" && fName != "schema_ref" {
			v.validateScalarRefField(fName, fVal, receipt)
		}
	}
}

func validateStringFieldBounds(fName, strVal string, receipt *PreflightDiagnosticReceipt) {
	if len(strVal) > maxMutationStringFieldBytes {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "max_length",
			Expected:          fmt.Sprintf("length <= %d bytes", maxMutationStringFieldBytes),
			Actual:            fmt.Sprintf("%d bytes", len(strVal)),
			Remediation:       fmt.Sprintf("Reduce size of %s below %d bytes", fName, maxMutationStringFieldBytes),
		})
	}
	if fName == "description" && len(strings.TrimSpace(strVal)) < minMutationDescriptionLength {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields.description",
			FailingConstraint: "min_length",
			Expected:          fmt.Sprintf("description length >= %d characters", minMutationDescriptionLength),
			Actual:            fmt.Sprintf("%d characters", len(strings.TrimSpace(strVal))),
			Remediation:       "Provide a description with at least 10 characters",
		})
	}
}

func (v *DefaultPreflightValidator) validateArrayRefField(fName string, fVal any, receipt *PreflightDiagnosticReceipt) {
	if fVal == nil {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "type_mismatch",
			Expected:          "array/slice of reference ID strings",
			Actual:            "nil",
			Remediation:       "Format reference fields as an array of valid string identifiers",
		})
		return
	}
	valKind := reflect.TypeOf(fVal).Kind()
	if valKind != reflect.Slice && valKind != reflect.Array {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "type_mismatch",
			Expected:          "array/slice of reference ID strings",
			Actual:            fmt.Sprintf("%T", fVal),
			Remediation:       "Format reference fields as an array of valid string identifiers",
		})
		return
	}
	rv := reflect.ValueOf(fVal)
	for idx := 0; idx < rv.Len(); idx++ {
		elem := rv.Index(idx).Interface()
		elemStr, ok := elem.(string)
		if !ok {
			receipt.Violations = append(receipt.Violations, SchemaViolation{
				FieldPath:         fmt.Sprintf("fields.%s[%d]", fName, idx),
				FailingConstraint: "reference_type_mismatch",
				Expected:          "string object ID reference",
				Actual:            fmt.Sprintf("%T (%v)", elem, elem),
				Remediation:       fmt.Sprintf("Every element in %s must be a valid object ID string", fName),
			})
			continue
		}
		if !v.isSafeRefID(elemStr) {
			receipt.Violations = append(receipt.Violations, SchemaViolation{
				FieldPath:         fmt.Sprintf("fields.%s[%d]", fName, idx),
				FailingConstraint: "invalid_reference_id",
				Expected:          "valid object ID matching PREFIX-XXXX without path separators",
				Actual:            elemStr,
				Remediation:       fmt.Sprintf("Use a valid canonical object ID in %s", fName),
			})
		}
	}
}

func (v *DefaultPreflightValidator) validateScalarRefField(fName string, fVal any, receipt *PreflightDiagnosticReceipt) {
	if fVal == nil {
		return
	}
	refStr, ok := fVal.(string)
	if !ok {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "reference_type_mismatch",
			Expected:          "string object ID reference",
			Actual:            fmt.Sprintf("%T (%v)", fVal, fVal),
			Remediation:       fmt.Sprintf("%s must be a valid object ID string", fName),
		})
		return
	}
	if refStr != "" && !v.isSafeRefID(refStr) {
		receipt.Violations = append(receipt.Violations, SchemaViolation{
			FieldPath:         "fields." + fName,
			FailingConstraint: "invalid_reference_id",
			Expected:          "valid object ID matching PREFIX-XXXX without path separators",
			Actual:            refStr,
			Remediation:       fmt.Sprintf("Use a valid canonical object ID in %s", fName),
		})
	}
}

// ValidateBatch evaluates a batch of mutations in-memory, aggregating results.
func (v *DefaultPreflightValidator) ValidateBatch(ctx context.Context, muts []Mutation) (*PreflightBatchReceipt, error) {
	batch := &PreflightBatchReceipt{
		Total:    len(muts),
		Receipts: make([]*PreflightDiagnosticReceipt, len(muts)),
		AllValid: true,
	}

	for i := range muts {
		r, err := v.Validate(ctx, &muts[i])
		if err != nil {
			return nil, err
		}
		batch.Receipts[i] = r
		if r.Valid {
			batch.ValidCount++
		} else {
			batch.InvalidCount++
			batch.AllValid = false
		}
	}

	return batch, nil
}

func parseEnumStrings(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		res := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				res = append(res, s)
			} else if item != nil {
				res = append(res, fmt.Sprintf("%v", item))
			}
		}
		return res
	default:
		return nil
	}
}

func parseNumericValue(val any) (float64, bool) {
	switch v := val.(type) {
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}
