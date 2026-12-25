package newcmd

import (
	"fmt"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// applyCriteriaDefaultCategory sets category on criteria drafts: an explicit
// non-blank --category wins; otherwise defaultCriteriaCategory (GH-949).
func applyCriteriaDefaultCategory(cmd *cobra.Command, kind string, objData map[string]any) {
	if kind != objects.KindCriteria || objData == nil {
		return
	}
	category := defaultCriteriaCategory
	if flagCat := getTrimmedStringFlag(cmd, criteriaCategoryFlag); flagCat != emptyValue {
		category = flagCat
	}
	objData[objects.FieldKeyCategory] = category
}

// applyPolicyDefaults ensures policy objects minted via `zqk new policy` always
// carry required schema fields (body, category, policy_type) (#1310).
func applyPolicyDefaults(cmd *cobra.Command, kind, title, body string, objData map[string]any) {
	if kind != objects.KindPolicy || objData == nil {
		return
	}
	policyBody := strings.TrimSpace(body)
	if flagBody := getTrimmedStringFlag(cmd, "body"); flagBody != emptyValue {
		policyBody = flagBody
	}
	if policyBody == emptyValue {
		policyBody = strings.TrimSpace(title)
	}
	if policyBody != emptyValue {
		objData["body"] = policyBody
	}

	category := "code_quality"
	if flagCat := getTrimmedStringFlag(cmd, "category"); flagCat != emptyValue {
		category = flagCat
	}
	objData[objects.FieldKeyCategory] = category

	policyType := "standard"
	if flagType := getTrimmedStringFlag(cmd, "policy-type"); flagType != emptyValue {
		policyType = flagType
	}
	objData["policy_type"] = policyType
}

// applyStrategicStatementDefaults ensures vision (narrative) and mission
// (mission_statement) objects always carry their required statement fields
// when minted via `zqk new vision|mission [--cas]` (GH-1213).
func applyStrategicStatementDefaults(cmd *cobra.Command, kind, title, body string, objData map[string]any) {
	if objData == nil {
		return
	}
	var flagName, fieldKey string
	switch kind {
	case objects.KindVision:
		flagName = "narrative"
		fieldKey = "narrative"
	case objects.KindMission:
		flagName = "mission-statement"
		fieldKey = "mission_statement"
	default:
		return
	}
	val := getTrimmedStringFlag(cmd, flagName)
	if val == emptyValue {
		if strings.TrimSpace(body) != emptyValue {
			val = strings.TrimSpace(body)
		} else {
			val = strings.TrimSpace(title)
		}
	}
	if val != emptyValue {
		objData[fieldKey] = val
	}
}

const (
	defaultWorkstreamOwnerRef   = "ACC-SYSTEM"
	defaultWorkstreamEntryPoint = "TBD — set via object update"
)

// applyWorkstreamDefaults ensures workstream objects minted via `zqk new workstream`
// carry a valid ACC-* owner_ref and a non-empty entry_point so they can be promoted
// without hitting an update/ref-add deadlock (#1347).
func applyWorkstreamDefaults(cmd *cobra.Command, kind, _ string, objData map[string]any) error {
	if kind != objects.KindWorkstream || objData == nil {
		return nil
	}
	ownerRef := getTrimmedStringFlag(cmd, "owner")
	if ownerRef == emptyValue {
		if cmd != nil {
			if proc, err := cli.NewProcessor(cmd); err == nil && proc != nil && proc.SecurityContext() != nil {
				acct := strings.TrimSpace(proc.SecurityContext().AccountID)
				if acct != emptyValue && authcred.ValidateOwnerRefProduction(acct) == nil {
					ownerRef = acct
				}
			}
		}
		if ownerRef == emptyValue {
			ownerRef = defaultWorkstreamOwnerRef
		}
	}
	if err := authcred.ValidateOwnerRefProduction(ownerRef); err != nil {
		return errfmt.Errorf("invalid --owner for workstream: %w", err)
	}
	objData[objects.FieldKeyOwnerRef] = ownerRef

	entryPoint := getTrimmedStringFlag(cmd, "entry-point")
	if entryPoint == emptyValue {
		entryPoint = defaultWorkstreamEntryPoint
	}
	objData[objects.FieldKeyEntryPoint] = entryPoint
	return nil
}

func getStringFlagSafe(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return emptyValue
	}
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return emptyValue
	}
	return val
}

func getTrimmedStringFlag(cmd *cobra.Command, name string) string {
	return strings.TrimSpace(getStringFlagSafe(cmd, name))
}

func getBoolFlagSafe(cmd *cobra.Command, name string) bool {
	return getBoolFlagWithDefault(cmd, name, false)
}

func getBoolFlagWithDefault(cmd *cobra.Command, name string, fallback bool) bool {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return fallback
	}
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		return fallback
	}
	return val
}

func getIntFlagSafe(cmd *cobra.Command, name string) int {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return 0
	}
	val, err := cmd.Flags().GetInt(name)
	if err != nil {
		return 0
	}
	return val
}

func getStringArrayFlagSafe(cmd *cobra.Command, name string) []string {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return nil
	}
	val, err := cmd.Flags().GetStringArray(name)
	if err != nil {
		return nil
	}
	return val
}

func handleMintPromote(cmd *cobra.Command, projectRoot, id, kind string) error {
	if !getBoolFlagSafe(cmd, "promote") {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Info("minted onto draft plane; promote not enqueued (pass --promote to opt in)").
			ObjectID(id).
			Kind(kind).
			Log()
		return nil
	}
	jobID, enqErr := enqueueMintPromoteJob(projectRoot, id)
	if enqErr != nil {
		return errfmt.Newf("minted %s on draft plane but failed to enqueue background promote", id).Wrap(enqErr)
	}
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Info("minted onto draft plane; background promote enqueued").
		ObjectID(id).
		Kind(kind).
		JobID(jobID).
		Log()
	return nil
}

func emitJITGuidanceTip(cmd *cobra.Command, kind string) {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONRPC || format == cli.FormatStream {
		return
	}
	var tip string
	switch kind {
	case objects.KindGoal:
		tip = "💡 Shift-Left Tip: Goals represent timeless strategic compass themes (outside of sprint/time boundaries) and decompose into 3–5 requirements (child requirement.goal_refs). Goals do NOT declare criteria_refs directly."
	case objects.KindRequirement:
		tip = "💡 Shift-Left Tip: Requirements are timeless functional contracts (never bound to time or priority plans). They own criteria_refs (>= 3 satisfying three-fold proof: static invariant, operational proof, negative boundary) verified 1:1 by a test_case."
	case objects.KindMilestone:
		tip = "💡 Shift-Left Tip: Milestones introduce chronological and time constraints — acting as time-bounded subgoals across delivered reality that priority plans aim toward."
	case objects.KindTestCase:
		tip = "💡 Shift-Left Tip: Test cases verify the criteria bundle for 1 requirement (1:1 feature contract verification)."
	case objects.KindBacklogItem:
		tip = "💡 Shift-Left Tip: Backlog items are atomic units of effort satisfying 1–3 criteria. Decompose work across 2–5 BLIs per plan to avoid scope-stacking."
	case objects.KindPriorityPlan:
		tip = "💡 Shift-Left Tip: Priority plans bound exactly 1 cycle of work (sprint/kanban batch, 2–5 BLIs aiming toward a milestone). Plans scope-lock upon entering in_progress to prevent drift."
	case objects.KindEpic:
		tip = "💡 Shift-Left Tip: Epics give human-legible semantic shape to the overall initiative (e.g. 'Interior Home Remodel' vs confusing abstract 'Phase 2/4'), grouping 2–5+ priority plans under a recognizable umbrella. Permissive by default (plans can be added in progress unless execution_locked=true)."
	case objects.KindTechnicalDebt:
		tip = "💡 Shift-Left Tip: Technical debt provides a tactical entry point into the non-functional behavior plane (code smells, test flakes, performance hotpaths, bug rollups). Rollups of tech debt items tell the anti-pattern story to institute lasting architectural and coding best practices."
	}
	if tip != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), color.CyanString(tip))
	}
}

func isStructuredOutputFormat(format cli.OutputFormat) bool {
	switch format {
	case cli.FormatJSON, cli.FormatYAML, cli.FormatJSONL, cli.FormatJSONRPC, cli.FormatStream:
		return true
	default:
		return false
	}
}

func hasNonEmptyRefField(objData map[string]any, keys ...string) bool {
	if objData == nil {
		return false
	}
	for _, key := range keys {
		switch v := objData[key].(type) {
		case string:
			if strings.TrimSpace(v) != emptyValue {
				return true
			}
		case []string:
			for _, item := range v {
				if strings.TrimSpace(item) != emptyValue {
					return true
				}
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
					return true
				}
			}
		}
	}
	return false
}

func resolveHintTargetID(id string, objData map[string]any) string {
	targetID := strings.TrimSpace(id)
	if targetID == emptyValue {
		targetID = strings.TrimSpace(objects.GetString(objData, objects.FieldKeyID))
	}
	if targetID == emptyValue {
		return "<id>"
	}
	return targetID
}

const (
	hintPlaceholderDescription          = "<describe this object>"
	hintPlaceholderQuestionText         = "<your question>"
	hintPlaceholderDebtType             = "maintainability"
	hintPlaceholderImpactAssessment     = "medium"
	hintPlaceholderTargetResolutionDate = "YYYY-MM-DD"
)

func appendMissingFieldUpdate(
	objData map[string]any,
	targetID, fieldKey, placeholder string,
	missing, commands *[]string,
) {
	if strings.TrimSpace(objects.GetString(objData, fieldKey)) != emptyValue {
		return
	}
	*missing = append(*missing, fieldKey)
	*commands = append(*commands, fmt.Sprintf(`%s %s --field %s=%q`, paths.CLIUsage("object", "update"), targetID, fieldKey, placeholder))
}

func firstPromotionMissingGuidance(kind, id string, objData map[string]any) (missing []string, commands []string) {
	switch kind {
	case objects.KindGoal, objects.KindRequirement, objects.KindBacklogItem,
		objects.KindMilestone, objects.KindPriorityPlan, objects.KindCriteria,
		objects.KindQuestion, objects.KindTechnicalDebt, objects.KindDecision,
		objects.KindEpic, objects.KindRoadmap, objects.KindTestCase:
	default:
		return nil, nil
	}
	targetID := resolveHintTargetID(id, objData)
	appendMissingFieldUpdate(objData, targetID, objects.FieldKeyDescription, hintPlaceholderDescription, &missing, &commands)
	switch kind {
	case objects.KindRequirement:
		if !hasNonEmptyRefField(objData, objects.FieldKeyCriteriaRefs) {
			missing = append(missing, objects.FieldKeyCriteriaRefs)
			commands = append(commands, fmt.Sprintf("%s %s <CRIT-id> (or %s %s)",
				paths.CLIUsage("object", "ref", "add"), targetID,
				paths.CLIUsage("workflow", "gen-trace-pipeline"), targetID))
		}
	case objects.KindBacklogItem:
		if !hasNonEmptyRefField(objData, "goal_ref", objects.FieldKeyGoalRefs, "requirement_ref", objects.FieldKeyRequirementRefs) {
			missing = append(missing, "goal_ref or requirement_refs")
			commands = append(commands, fmt.Sprintf("%s %s <GOAL-id-or-REQ-id>", paths.CLIUsage("object", "ref", "add"), targetID))
		}
	case objects.KindQuestion:
		appendMissingFieldUpdate(objData, targetID, objects.FieldKeyQuestionText, hintPlaceholderQuestionText, &missing, &commands)
	case objects.KindTechnicalDebt:
		appendMissingFieldUpdate(objData, targetID, objects.FieldKeyDebtType, hintPlaceholderDebtType, &missing, &commands)
		appendMissingFieldUpdate(objData, targetID, objects.FieldKeyImpactAssessment, hintPlaceholderImpactAssessment, &missing, &commands)
		appendMissingFieldUpdate(objData, targetID, objects.FieldKeyTargetResolutionDate, hintPlaceholderTargetResolutionDate, &missing, &commands)
	}
	return missing, commands
}

func emitFirstPromotionReadinessHint(cmd *cobra.Command, kind, id string, objData map[string]any, wantCAS bool) {
	if cmd == nil || wantCAS {
		return
	}
	if cli.IsQuiet(cmd) || getBoolFlagSafe(cmd, cli.FlagQuiet) || isStructuredOutputFormat(cli.GetFormat(cmd)) {
		return
	}
	missing, commands := firstPromotionMissingGuidance(kind, id, objData)
	if len(missing) == 0 {
		return
	}
	targetID := resolveHintTargetID(id, objData)
	var sb strings.Builder
	sb.WriteString("Next (" + kind + " " + targetID + " — missing for first promotion: " + strings.Join(missing, ", ") + "):\n")
	for _, c := range commands {
		sb.WriteString("  " + c + "\n")
	}
	sb.WriteString("  " + paths.CLIUsage("object", "promote") + " " + targetID + "\n")
	if _, err := fmt.Fprint(cmd.ErrOrStderr(), sb.String()); err != nil {
		logging.LogSwallowedError(err)
	}
}

func ensureRelationalFlags(cmd *cobra.Command) {
	if cmd == nil || cmd.Flags() == nil {
		return
	}
	flags := cmd.Flags()
	if flags.Lookup("plan") == nil {
		flags.String("plan", "", "Link priority plan reference")
	}
	if flags.Lookup("req") == nil {
		flags.String("req", "", "Link parent requirement")
	}
	if flags.Lookup("goal") == nil {
		flags.String("goal", "", "Link root goal")
	}
	if flags.Lookup("bli") == nil {
		flags.String("bli", "", "Link backlog item reference")
	}
	if flags.Lookup("criteria") == nil {
		flags.String("criteria", "", "Link criteria reference")
	}
}

var allRelationalFlagNames = []string{"plan", "req", "goal", "bli", "criteria"}

func kindSupportsRelationalFlag(kind, flagName string) bool {
	switch flagName {
	case "plan":
		return kind == objects.KindPriorityPlan ||
			kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) ||
			kindSupportsField(kind, objects.FieldKeyPriorityPlanRefs)
	case "req":
		return kind == objects.KindPriorityPlan ||
			kind == objects.KindCriteria ||
			kindSupportsField(kind, objects.FieldKeyRequirementRefs) ||
			kindSupportsField(kind, "requirement_ref")
	case "goal":
		return kind == objects.KindPriorityPlan ||
			kindSupportsField(kind, objects.FieldKeyGoalRefs) ||
			kindSupportsField(kind, "goal_ref") ||
			kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs) ||
			kindSupportsField(kind, objects.FieldKeyLinkedGoalRefs)
	case "bli":
		return kind == objects.KindCriteria ||
			kindSupportsField(kind, objects.FieldKeyBacklogItemRefs) ||
			kindSupportsField(kind, objects.FieldKeyBacklogItemRef) ||
			kindSupportsField(kind, "backlog_ref")
	case "criteria":
		return kindSupportsField(kind, objects.FieldKeyCriteriaRefs) ||
			kindSupportsField(kind, "criteria_ref") ||
			kindSupportsField(kind, objects.FieldKeyValidationCriteriaRefs)
	default:
		return false
	}
}

func supportedRelationalFlags(kind string) []string {
	var supported []string
	for _, name := range allRelationalFlagNames {
		if kindSupportsRelationalFlag(kind, name) {
			supported = append(supported, "--"+name)
		}
	}
	return supported
}

func hideUnsupportedRelationalFlags(cmd *cobra.Command, kind string) {
	if cmd == nil || cmd.Flags() == nil {
		return
	}
	for _, name := range allRelationalFlagNames {
		if !kindSupportsRelationalFlag(kind, name) {
			if err := cmd.Flags().MarkHidden(name); err != nil {
				continue
			}
		}
	}
}

func unsupportedRelationalFlagError(kind, flagName string) error {
	refAddCmd := paths.CLIUsage("object", "ref", "add")
	supported := supportedRelationalFlags(kind)
	if len(supported) == 0 {
		return errfmt.Errorf("flag --%s is not supported for kind %q (no relational link flags supported; use '%s' for links)", flagName, kind, refAddCmd)
	}
	return errfmt.Errorf("flag --%s is not supported for kind %q (supported link flags: %s; use '%s' for other links)", flagName, kind, strings.Join(supported, ", "), refAddCmd)
}

func parseRelationalRefs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	var result []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			result = append(result, s)
		}
	}
	return result
}

func appendUniqueStrings(slice []string, items ...string) []string {
	seen := make(map[string]struct{})
	for _, s := range slice {
		seen[s] = struct{}{}
	}
	for _, it := range items {
		if _, ok := seen[it]; !ok && it != "" {
			seen[it] = struct{}{}
			slice = append(slice, it)
		}
	}
	return slice
}

func appendRefToObjData(objData map[string]any, field string, refs ...string) {
	if len(refs) == 0 {
		return
	}
	existing, ok := objData[field]
	if !ok || existing == nil {
		objData[field] = refs
		return
	}
	switch v := existing.(type) {
	case []string:
		objData[field] = appendUniqueStrings(v, refs...)
	case []any:
		var asStrings []string
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				asStrings = append(asStrings, s)
			}
		}
		objData[field] = appendUniqueStrings(asStrings, refs...)
	default:
		objData[field] = refs
	}
}

var coreKindRefFields = map[string]map[string]struct{}{
	objects.KindBacklogItem: {
		objects.FieldKeyPriorityPlanRef: {},
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyWorkstreamRefs:  {},
	},
	objects.KindRequirement: {
		objects.FieldKeyGoalRefs:     {},
		objects.FieldKeyCriteriaRefs: {},
	},
	objects.KindTestCase: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindCriteria: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindPriorityPlan: {
		objects.FieldKeyWorkstreamRefs:    {},
		objects.FieldKeyRelatedObjectRefs: {},
		objects.FieldKeyRequirementRefs:   {},
	},
	objects.KindGoal: {},
	objects.KindMilestone: {
		objects.FieldKeyGoalRefs:     {},
		objects.FieldKeyCriteriaRefs: {},
	},
	objects.KindEpic: {
		objects.FieldKeyPriorityPlanRefs: {},
		objects.FieldKeyRequirementRefs:  {},
		objects.FieldKeyGoalRefs:         {},
		objects.FieldKeyBacklogItemRefs:  {},
	},
	objects.KindTechnicalDebt: {
		objects.FieldKeyGoalRefs: {},
		"backlog_ref":            {},
	},
	objects.KindAgentTask: {
		objects.FieldKeyPriorityPlanRef:        {},
		objects.FieldKeyRequirementRefs:        {},
		objects.FieldKeyValidationCriteriaRefs: {},
	},
	objects.KindDecision: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindQuestion: {
		objects.FieldKeyBlockingGoalRefs: {},
	},
	objects.KindDocEntry: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindRelease: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyCriteriaRefs:    {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindPipeline: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
	},
	objects.KindCodeReference: {
		objects.FieldKeyRequirementRefs: {},
		objects.FieldKeyGoalRefs:        {},
		objects.FieldKeyBacklogItemRefs: {},
	},
	objects.KindRoadmap: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindVision: {
		objects.FieldKeyGoalRefs: {},
	},
	objects.KindMission: {
		objects.FieldKeyGoalRefs: {},
	},
}

func isForbiddenRelField(kind, field string) bool {
	switch kind {
	case objects.KindGoal:
		if field == objects.FieldKeyCriteriaRefs || field == objects.FieldKeyPriorityPlanRef || field == objects.FieldKeyPriorityPlanRefs {
			return true
		}
	case objects.KindRequirement:
		if field == objects.FieldKeyPriorityPlanRef || field == objects.FieldKeyPriorityPlanRefs {
			return true
		}
	case objects.KindPriorityPlan:
		if field == objects.FieldKeyBacklogItemRefs || field == objects.FieldKeyBacklogItemRef {
			return true
		}
	case objects.KindCriteria:
		if field == objects.FieldKeyRequirementRefs || field == "requirement_ref" || field == objects.FieldKeyMilestoneRefs {
			return true
		}
	}
	return false
}

func kindSupportsField(kind, field string) bool {
	if isForbiddenRelField(kind, field) {
		return false
	}
	if fields, ok := coreKindRefFields[kind]; ok {
		if _, has := fields[field]; has {
			return true
		}
	}
	if kf, ok := objects.GetGlobalFieldRegistry().GetFieldsForKindIfLoaded(kind); ok && kf != nil {
		for _, f := range kf.AllFields {
			if f.Name == field {
				return true
			}
		}
	}
	specLoader := objects.GetGlobalSpecLoader()
	if spec, err := specLoader.LoadSpecWithInheritance(kind + ".yaml"); err == nil && spec != nil {
		if spec.ResolvedFields != nil {
			if _, ok := spec.ResolvedFields[field]; ok {
				return true
			}
		}
		if spec.Fields != nil {
			if _, ok := spec.Fields[field]; ok {
				return true
			}
		}
	}
	return false
}

func inheritFromPriorityPlan(cmd *cobra.Command, kind, planID string, objData map[string]any) {
	if planID == "" {
		return
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return
	}
	resolvedPlanID, err := proc.ResolveSemanticArgument(proc.OperationContext(), objects.KindPriorityPlan, planID)
	if err != nil || resolvedPlanID == "" {
		resolvedPlanID = planID
	}
	planObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), resolvedPlanID)
	if err != nil || planObj == nil {
		return
	}

	if kindSupportsField(kind, objects.FieldKeyGoalRefs) {
		goalRefs := extractPlanInheritedRefs(planObj, objects.FieldKeyGoalRefs, "GOAL-", "goal:")
		if len(goalRefs) > 0 {
			appendRefToObjData(objData, objects.FieldKeyGoalRefs, goalRefs...)
		}
	}

	if kindSupportsField(kind, objects.FieldKeyWorkstreamRefs) {
		wsRefs := extractPlanInheritedRefs(planObj, objects.FieldKeyWorkstreamRefs, "WS-", "workstream:")
		if len(wsRefs) > 0 {
			appendRefToObjData(objData, objects.FieldKeyWorkstreamRefs, wsRefs...)
		}
	} else if kindSupportsField(kind, objects.FieldKeyWorkstreamRef) {
		if firstWS := firstStringFromField(planObj[objects.FieldKeyWorkstreamRefs]); firstWS != "" {
			if _, exists := objData[objects.FieldKeyWorkstreamRef]; !exists {
				objData[objects.FieldKeyWorkstreamRef] = firstWS
			}
		}
	}
}

func extractPlanInheritedRefs(planObj map[string]any, directField, upperPrefix, lowerPrefix string) []string {
	var refs []string
	switch v := planObj[directField].(type) {
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				refs = append(refs, s)
			}
		}
	case []string:
		refs = append(refs, v...)
	}
	switch rel := planObj[objects.FieldKeyRelatedObjectRefs].(type) {
	case []any:
		for _, item := range rel {
			if s, ok := item.(string); ok && (strings.HasPrefix(strings.ToUpper(s), upperPrefix) || strings.HasPrefix(strings.ToLower(s), lowerPrefix)) {
				refs = append(refs, s)
			}
		}
	case []string:
		for _, s := range rel {
			if strings.HasPrefix(strings.ToUpper(s), upperPrefix) || strings.HasPrefix(strings.ToLower(s), lowerPrefix) {
				refs = append(refs, s)
			}
		}
	}
	return refs
}

func firstStringFromField(raw any) string {
	switch v := raw.(type) {
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return s
			}
		}
	case []string:
		if len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// pendingInverseLink represents a relational link from a target parent object
// back to the newly minted object (e.g. `zqk new criteria --bli BLI-1` appends
// the minted CRIT-* ID to BLI-1's criteria_refs) (#1346).
type pendingInverseLink struct {
	flagName    string
	targetIDs   []string
	targetField string
}

func resolveAndValidateRelationalRefs(cmd *cobra.Command, rawRefs []string) ([]string, error) {
	if len(rawRefs) == 0 {
		return nil, nil
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, errfmt.Errorf("failed to initialize processor for relational reference validation: %w", err)
	}
	resolved := make([]string, 0, len(rawRefs))
	for _, rawTarget := range rawRefs {
		targetID, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", rawTarget)
		if err != nil {
			return nil, errfmt.Errorf("failed to resolve target ID %s: %w", rawTarget, err)
		}
		if _, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), targetID); err != nil {
			return nil, errfmt.Errorf("target object %s not found: %w", targetID, err)
		}
		resolved = append(resolved, targetID)
	}
	return resolved, nil
}

func applyRelationalFlags(cmd *cobra.Command, kind string, objData map[string]any) ([]pendingInverseLink, error) {
	if cmd == nil || cmd.Flags() == nil {
		return nil, nil
	}

	planFlag := getTrimmedStringFlag(cmd, "plan")
	reqFlag := getTrimmedStringFlag(cmd, "req")
	goalFlag := getTrimmedStringFlag(cmd, "goal")
	bliFlag := getTrimmedStringFlag(cmd, "bli")
	critFlag := getTrimmedStringFlag(cmd, "criteria")

	var inverseLinks []pendingInverseLink
	if kind == objects.KindPriorityPlan {
		if err := applyPriorityPlanPrimaryFlags(cmd, objData, planFlag, reqFlag, goalFlag); err != nil {
			return nil, err
		}
	} else {
		primaryInverse, err := applyNonPlanPrimaryRelationalFlags(cmd, kind, objData, planFlag, reqFlag, goalFlag)
		if err != nil {
			return nil, err
		}
		inverseLinks = append(inverseLinks, primaryInverse...)
	}

	bliInverse, err := applyBLIRelationalFlag(cmd, kind, objData, bliFlag)
	if err != nil {
		return nil, err
	}
	inverseLinks = append(inverseLinks, bliInverse...)

	if err := applyCriteriaRelationalFlag(cmd, kind, objData, critFlag); err != nil {
		return nil, err
	}

	return inverseLinks, nil
}

func applyPriorityPlanPrimaryFlags(cmd *cobra.Command, objData map[string]any, planFlag, reqFlag, goalFlag string) error {
	planRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(planFlag))
	if err != nil {
		return err
	}
	reqRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(reqFlag))
	if err != nil {
		return err
	}
	goalRefs, err := resolveAndValidateRelationalRefs(cmd, parseRelationalRefs(goalFlag))
	if err != nil {
		return err
	}
	applyPriorityPlanRelationalFlags(objData, planRefs, reqRefs, goalRefs)
	return nil
}

func applyNonPlanPrimaryRelationalFlags(cmd *cobra.Command, kind string, objData map[string]any, planFlag, reqFlag, goalFlag string) ([]pendingInverseLink, error) {
	var inverseLinks []pendingInverseLink

	if planRefs := parseRelationalRefs(planFlag); len(planRefs) > 0 {
		if !kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) && !kindSupportsField(kind, objects.FieldKeyPriorityPlanRefs) {
			return nil, unsupportedRelationalFlagError(kind, "plan")
		}
		var err error
		if planRefs, err = resolveAndValidateRelationalRefs(cmd, planRefs); err != nil {
			return nil, err
		}
		if kindSupportsField(kind, objects.FieldKeyPriorityPlanRef) {
			objData[objects.FieldKeyPriorityPlanRef] = planRefs[0]
		} else {
			appendRefToObjData(objData, objects.FieldKeyPriorityPlanRefs, planRefs...)
		}
		inheritFromPriorityPlan(cmd, kind, planRefs[0], objData)
	}

	if reqRefs := parseRelationalRefs(reqFlag); len(reqRefs) > 0 {
		if !kindSupportsField(kind, objects.FieldKeyRequirementRefs) && !kindSupportsField(kind, "requirement_ref") && kind != objects.KindCriteria {
			return nil, unsupportedRelationalFlagError(kind, "req")
		}
		var err error
		if reqRefs, err = resolveAndValidateRelationalRefs(cmd, reqRefs); err != nil {
			return nil, err
		}
		switch {
		case kindSupportsField(kind, objects.FieldKeyRequirementRefs):
			appendRefToObjData(objData, objects.FieldKeyRequirementRefs, reqRefs...)
		case kindSupportsField(kind, "requirement_ref"):
			objData["requirement_ref"] = reqRefs[0]
		default:
			inverseLinks = append(inverseLinks, pendingInverseLink{
				flagName:    "req",
				targetIDs:   reqRefs,
				targetField: objects.FieldKeyCriteriaRefs,
			})
		}
	}

	if goalRefs := parseRelationalRefs(goalFlag); len(goalRefs) > 0 {
		if !kindSupportsField(kind, objects.FieldKeyGoalRefs) &&
			!kindSupportsField(kind, "goal_ref") &&
			!kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs) &&
			!kindSupportsField(kind, objects.FieldKeyLinkedGoalRefs) {
			return nil, unsupportedRelationalFlagError(kind, "goal")
		}
		var err error
		if goalRefs, err = resolveAndValidateRelationalRefs(cmd, goalRefs); err != nil {
			return nil, err
		}
		switch {
		case kindSupportsField(kind, objects.FieldKeyGoalRefs):
			appendRefToObjData(objData, objects.FieldKeyGoalRefs, goalRefs...)
		case kindSupportsField(kind, "goal_ref"):
			objData["goal_ref"] = goalRefs[0]
		case kindSupportsField(kind, objects.FieldKeyBlockingGoalRefs):
			appendRefToObjData(objData, objects.FieldKeyBlockingGoalRefs, goalRefs...)
		default:
			appendRefToObjData(objData, objects.FieldKeyLinkedGoalRefs, goalRefs...)
		}
	}

	return inverseLinks, nil
}

func applyBLIRelationalFlag(cmd *cobra.Command, kind string, objData map[string]any, bliFlag string) ([]pendingInverseLink, error) {
	bliRefs := parseRelationalRefs(bliFlag)
	if len(bliRefs) == 0 {
		return nil, nil
	}
	if !kindSupportsField(kind, objects.FieldKeyBacklogItemRefs) &&
		!kindSupportsField(kind, objects.FieldKeyBacklogItemRef) &&
		!kindSupportsField(kind, "backlog_ref") &&
		kind != objects.KindCriteria {
		return nil, unsupportedRelationalFlagError(kind, "bli")
	}
	var err error
	if bliRefs, err = resolveAndValidateRelationalRefs(cmd, bliRefs); err != nil {
		return nil, err
	}
	switch {
	case kindSupportsField(kind, objects.FieldKeyBacklogItemRefs):
		appendRefToObjData(objData, objects.FieldKeyBacklogItemRefs, bliRefs...)
	case kindSupportsField(kind, objects.FieldKeyBacklogItemRef):
		objData[objects.FieldKeyBacklogItemRef] = bliRefs[0]
	case kindSupportsField(kind, "backlog_ref"):
		objData["backlog_ref"] = bliRefs[0]
	default:
		// Backlog items own criteria_refs; link inversely after mint (#1346).
		return []pendingInverseLink{{
			flagName:    "bli",
			targetIDs:   bliRefs,
			targetField: objects.FieldKeyCriteriaRefs,
		}}, nil
	}
	return nil, nil
}

func applyCriteriaRelationalFlag(cmd *cobra.Command, kind string, objData map[string]any, critFlag string) error {
	critRefs := parseRelationalRefs(critFlag)
	if len(critRefs) == 0 {
		return nil
	}
	if !kindSupportsField(kind, objects.FieldKeyCriteriaRefs) &&
		!kindSupportsField(kind, "criteria_ref") &&
		!kindSupportsField(kind, objects.FieldKeyValidationCriteriaRefs) {
		return unsupportedRelationalFlagError(kind, "criteria")
	}
	var err error
	if critRefs, err = resolveAndValidateRelationalRefs(cmd, critRefs); err != nil {
		return err
	}
	switch {
	case kindSupportsField(kind, objects.FieldKeyCriteriaRefs):
		appendRefToObjData(objData, objects.FieldKeyCriteriaRefs, critRefs...)
	case kindSupportsField(kind, "criteria_ref"):
		objData["criteria_ref"] = critRefs[0]
	default:
		appendRefToObjData(objData, objects.FieldKeyValidationCriteriaRefs, critRefs...)
	}
	return nil
}

// applyPendingInverseLinks appends mintedID to each parent target's targetField
// (e.g. BLI.criteria_refs or REQ.criteria_refs) after the child object is minted (#1346).
func applyPendingInverseLinks(cmd *cobra.Command, mintedID, mintedKind string, links []pendingInverseLink) error {
	if len(links) == 0 {
		return nil
	}
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return errfmt.Newf("minted %s %s, but failed to initialize processor for inverse linking", mintedKind, mintedID).Wrap(err)
	}
	for _, link := range links {
		for _, rawTarget := range link.targetIDs {
			targetID, resErr := proc.ResolveSemanticArgument(proc.OperationContext(), "", rawTarget)
			if resErr != nil || targetID == emptyValue {
				targetID = rawTarget
			}
			targetObj, readErr := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), targetID)
			if readErr != nil || targetObj == nil {
				return errfmt.Errorf("minted %s %s, but failed to link --%s %s: target object not found: %v", mintedKind, mintedID, link.flagName, targetID, readErr)
			}
			var existing []string
			switch v := targetObj[link.targetField].(type) {
			case []string:
				existing = append(existing, v...)
			case []any:
				for _, item := range v {
					if s, ok := item.(string); ok && s != emptyValue {
						existing = append(existing, s)
					}
				}
			}
			updated := appendUniqueStrings(existing, mintedID)
			asAny := make([]any, len(updated))
			for i, s := range updated {
				asAny[i] = s
			}
			if updErr := proc.Storage().Update(proc.OperationContext(), proc.SecurityContext(), targetID, map[string]any{
				link.targetField: asAny,
			}); updErr != nil {
				if strings.Contains(updErr.Error(), "cross-plane") {
					return errfmt.Errorf("minted %s %s, but failed to link --%s %s (target is in CAS; pass --cas to mint %s directly into CAS): %w", mintedKind, mintedID, link.flagName, targetID, mintedKind, updErr)
				}
				return errfmt.Errorf("minted %s %s, but failed to link --%s %s: %w", mintedKind, mintedID, link.flagName, targetID, updErr)
			}
			if targetKind := objects.GetString(targetObj, objects.FieldKeyKind); targetKind != emptyValue {
				if flushErr := storage.FlushListingIndexForProjectRoot(proc.ProjectRoot(), targetKind); flushErr != nil {
					logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
						Warn("failed to flush listing index after inverse link").
						Kind(targetKind).
						WithError(flushErr).
						Log()
				}
			}
		}
	}
	return nil
}

// shouldAutoTracePipeline is the mint-time fail-closed for REQ/GOAL/MIL.
// Test roots skip so unit tests do not apply a full scenario bundle.
// TRACK: POL-AGENT-TPM-TRACE-PIPELINE-001
func shouldAutoTracePipeline(cmd *cobra.Command, kind string) bool {
	return shouldAutoTracePipelineConfigured(cmd, kind, zqkenv.IsInTest(), strings.TrimSpace(zqkenv.TestRoot().Get()) != emptyValue)
}

func shouldAutoTracePipelineConfigured(cmd *cobra.Command, kind string, inTest bool, hasTestRoot bool) bool {
	// Auto-trace pipeline is disabled by default to prevent ghost test/criteria clutter and graph pollution (DEF-ZQK-TPM-TRACE-001).
	// Trace pipeline is opt-in via --trace-pipeline on requirements, or via `zqk workflow gen-trace-pipeline <REQ-id>`.
	if inTest || hasTestRoot {
		return false
	}
	switch kind {
	case objects.KindRequirement:
	default:
		return false
	}
	if cmd == nil || cmd.Flags() == nil {
		return false
	}
	if !getBoolFlagSafe(cmd, "trace-pipeline") {
		return false
	}
	return !getBoolFlagSafe(cmd, "skip-trace-pipeline")
}
