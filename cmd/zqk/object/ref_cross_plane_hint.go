package object

import (
	"fmt"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/validation"
)

const (
	crossPlaneRefDeniedBaseFmt            = "association denied: CAS object %s (%s) cannot reference draft-plane object %s (%s); cross-plane references prohibited"
	crossPlanePromoteReadyFmt             = "%s. Promote %s to CAS first: %s"
	crossPlanePromoteMissingFieldsFmt     = "%s. Promote %s to CAS first (missing required field(s): %s). Hint: %s && %s"
	crossPlanePlaceholderDescription      = "<describe this object>"
	crossPlanePlaceholderQuestionText     = "<your question>"
	crossPlanePlaceholderDebtType         = "maintainability"
	crossPlanePlaceholderImpactAssessment = "medium"
	crossPlanePlaceholderTargetDate       = "YYYY-MM-DD"
	crossPlanePlaceholderDefault          = "<value>"
	crossPlaneCLIObjSubcmd                = "object"
	crossPlaneCLIUpdateSubcmd             = "update"
	crossPlaneCLIPromoteSubcmd            = "promote"
)

// formatCrossPlaneRefError formats a cross-plane association refusal with an
// actionable, read-only promotion hint inspecting the in-memory draft object for
// missing first-promotion required fields (GitHub #3379).
func formatCrossPlaneRefError(casID, casKind, draftID, draftKind string, draftObj map[string]any) error {
	base := fmt.Sprintf(crossPlaneRefDeniedBaseFmt, casID, casKind, draftID, draftKind)
	promoteCmd := fmt.Sprintf("%s %s", paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd), draftID)
	missing := missingDraftRequiredFields(draftKind, draftObj)
	if len(missing) == 0 {
		return errfmt.Errorf(crossPlanePromoteReadyFmt, base, draftID, promoteCmd)
	}
	updateCmd := buildDraftRequiredFieldsUpdateCmd(draftID, missing)
	return errfmt.Errorf(
		crossPlanePromoteMissingFieldsFmt,
		base,
		draftID,
		strings.Join(missing, ", "),
		updateCmd,
		promoteCmd,
	)
}

func missingDraftRequiredFields(draftKind string, draftObj map[string]any) []string {
	kind := strings.TrimSpace(draftKind)
	if draftObj == nil || kind == emptyValue {
		return nil
	}
	if spec := loadSpecForKind(kind); spec != nil && len(spec.ResolvedFields) > 0 {
		return missingRequiredFieldsFromSpec(spec, draftObj)
	}
	return missingRequiredFieldsFallback(kind, draftObj)
}

func missingRequiredFieldsFromSpec(spec *objects.Spec, draftObj map[string]any) []string {
	var missing []string
	for fieldName, rawDef := range spec.ResolvedFields {
		if isSystemManagedRequiredField(fieldName) {
			continue
		}
		fieldMap, ok := rawDef.(map[string]any)
		if !ok {
			continue
		}
		rules, ok := validation.ExtractValidationRules(fieldMap)
		if !ok {
			continue
		}
		required, _ := rules["required"].(bool)
		if !required || hasMachineSpecDefault(fieldMap) {
			continue
		}
		val, exists := draftObj[fieldName]
		if validation.ValidateRequiredField(fieldName, val, exists, true) != nil {
			missing = append(missing, fieldName)
		}
	}
	sort.Strings(missing)
	return missing
}

func missingRequiredFieldsFallback(kind string, draftObj map[string]any) []string {
	var required []string
	switch kind {
	case objects.KindQuestion:
		required = []string{objects.FieldKeyDescription, objects.FieldKeyQuestionText}
	case objects.KindTechnicalDebt:
		required = []string{
			objects.FieldKeyDebtType,
			objects.FieldKeyDescription,
			objects.FieldKeyImpactAssessment,
			objects.FieldKeyTargetResolutionDate,
		}
	case objects.KindGoal, objects.KindRequirement, objects.KindBacklogItem,
		objects.KindMilestone, objects.KindPriorityPlan, objects.KindCriteria,
		objects.KindDecision, objects.KindEpic, objects.KindRoadmap, objects.KindTestCase:
		required = []string{objects.FieldKeyDescription}
	default:
		return nil
	}
	var missing []string
	for _, fieldName := range required {
		val, exists := draftObj[fieldName]
		if validation.ValidateRequiredField(fieldName, val, exists, true) != nil {
			missing = append(missing, fieldName)
		}
	}
	sort.Strings(missing)
	return missing
}

func isSystemManagedRequiredField(fieldName string) bool {
	switch fieldName {
	case objects.FieldKeyID,
		objects.FieldKeyKind,
		objects.FieldKeyStatus,
		objects.FieldKeySchemaVersion,
		objects.FieldKeyCreatedAt,
		objects.FieldKeyCreatedBy,
		objects.FieldKeyUpdatedAt,
		objects.FieldKeyUpdatedBy:
		return true
	default:
		return false
	}
}

func hasMachineSpecDefault(fieldMap map[string]any) bool {
	defVal, ok := fieldMap["default"]
	if !ok || defVal == nil {
		return false
	}
	switch strings.TrimSpace(fmt.Sprint(defVal)) {
	case emptyValue, "required at creation", "none (required at creation)", "required", "optional", "TBD", "tbd":
		return false
	default:
		return true
	}
}

func buildDraftRequiredFieldsUpdateCmd(draftID string, missing []string) string {
	var sb strings.Builder
	sb.WriteString(paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIUpdateSubcmd))
	sb.WriteString(" ")
	sb.WriteString(draftID)
	for _, fieldName := range missing {
		fmt.Fprintf(&sb, " --field %s=%q", fieldName, crossPlaneFieldPlaceholder(fieldName))
	}
	return sb.String()
}

func crossPlaneFieldPlaceholder(fieldName string) string {
	switch fieldName {
	case objects.FieldKeyDescription:
		return crossPlanePlaceholderDescription
	case objects.FieldKeyQuestionText:
		return crossPlanePlaceholderQuestionText
	case objects.FieldKeyDebtType:
		return crossPlanePlaceholderDebtType
	case objects.FieldKeyImpactAssessment:
		return crossPlanePlaceholderImpactAssessment
	case objects.FieldKeyTargetResolutionDate:
		return crossPlanePlaceholderTargetDate
	default:
		return crossPlanePlaceholderDefault
	}
}
