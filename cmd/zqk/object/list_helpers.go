package object

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

// ListFlags is an alias for the shared QueryFlags for backward compatibility
type ListFlags = clipkg.QueryFlags

const listFlagSortAsc = "sort-asc"

// parseListFlags parses all list command flags using shared utilities
// Adds object-specific logic: dynamic synonym resolution and quiet profile filters
func parseListFlags(cmd *cobra.Command, proc *cli.Processor) (*ListFlags, NamespaceQueryScope, error) {
	// Use shared flag parsing utility (pass proc as Logger interface)
	flags, err := clipkg.ParseQueryFlags(cmd, proc.Logger(), ParseFilterString)
	if err != nil {
		return nil, NamespaceQueryScope{}, err
	}

	// Object-specific: Apply --sort-desc shorthand (and reject conflict with explicit --sort-asc=true)
	if err := applySortDescFlag(cmd, flags); err != nil {
		return nil, NamespaceQueryScope{}, err
	}

	// Object-specific: Resolve dynamic synonyms (e.g., "current" for priority_plan_ref)
	for fieldName, filterValue := range flags.Filters {
		if strValue, ok := filterValue.(string); ok {
			resolvedValue, err := resolveDynamicSynonym(fieldName, strValue, proc.OperationContext(), proc.Storage())
			if err != nil {
				logging.FluentEvent(proc.Logger()).Error("Failed to resolve dynamic synonym", err).
					String("field", fieldName).
					String("value", strValue).
					Log()
				return nil, NamespaceQueryScope{}, errfmt.Errorf("failed to resolve dynamic synonym '%s' for field '%s': %w", strValue, fieldName, err)
			}
			flags.Filters[fieldName] = resolvedValue
		}
	}

	// Object-specific: Apply --status CSV/repeatable shorthand filter before quiet profile defaults
	if err := applyStatusFilterFlag(cmd, flags.Filters); err != nil {
		return nil, NamespaceQueryScope{}, err
	}

	// Object-specific: Apply --plan shorthand (priority_plan_ref) with fail-closed existence check
	if err := applyPlanFilterFlag(cmd, proc, flags.Filters); err != nil {
		return nil, NamespaceQueryScope{}, err
	}

	// Object-specific: Apply --epic shorthand (priority_plan_refs → priority_plan_ref $in) with fail-closed existence check
	if err := applyEpicFilterFlag(cmd, proc, flags.Filters); err != nil {
		return nil, NamespaceQueryScope{}, err
	}

	// Object-specific: Apply quiet profile filters (exclude terminal statuses)
	applyQuietProfileFilters(cmd, flags.Filters)

	// Object-specific: Enforce context isolation boundaries
	scope := applyNamespaceBoundaries(cmd, flags.Filters)

	return flags, scope, nil
}

// parseStatusFilterValues splits comma-separated status segments across one or more
// --status flag values, trimming whitespace, ignoring empty segments, and deduplicating
// while preserving order.
func parseStatusFilterValues(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

// applyStatusFilterFlag translates --status shorthand values into filters["status"],
// matching --filter status=... and --filter status="a|b" ($in) semantics.
func applyStatusFilterFlag(cmd *cobra.Command, filters map[string]any) error {
	if cmd == nil || cmd.Flags().Lookup(bldr_cli_cmd_v1.FlagObjectListStatus) == nil {
		return nil
	}
	raw, err := cmd.Flags().GetStringArray(bldr_cli_cmd_v1.FlagObjectListStatus)
	if err != nil {
		return err
	}
	statuses := parseStatusFilterValues(raw)
	switch len(statuses) {
	case 0:
		return nil
	case 1:
		filters[objects.FieldKeyStatus] = statuses[0]
	default:
		filters[objects.FieldKeyStatus] = map[string]any{string(storage.OpIn): statuses}
	}
	return nil
}

const planFilterIDPrefix = "PRI-"

// applyPlanFilterFlag translates --plan into filters["priority_plan_ref"] after
// fail-closed validation: value must be a PRI-* ID and the priority plan must exist.
func applyPlanFilterFlag(cmd *cobra.Command, proc *cli.Processor, filters map[string]any) error {
	if cmd == nil || proc == nil || filters == nil || cmd.Flags().Lookup(bldr_cli_cmd_v1.FlagObjectListPlan) == nil {
		return nil
	}
	raw, err := cmd.Flags().GetString(bldr_cli_cmd_v1.FlagObjectListPlan)
	if err != nil {
		return err
	}
	planID := strings.TrimSpace(raw)
	if planID == emptyValue {
		return nil
	}
	if !strings.HasPrefix(planID, planFilterIDPrefix) {
		return errfmt.Errorf("invalid --plan value %q: expected a priority plan ID (%s*)", planID, planFilterIDPrefix)
	}
	_, err = proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), planID)
	if err != nil {
		if storage.IsObjectNotFound(err) {
			return errfmt.Errorf("unknown --plan %s: priority plan not found", planID)
		}
		return errfmt.Errorf("failed to validate --plan %s: %w", planID, err)
	}
	filters[objects.FieldKeyPriorityPlanRef] = planID
	return nil
}

const epicFilterIDPrefix = "EPC-"

// applyEpicFilterFlag translates --epic into filters["priority_plan_ref"] = {$in: epic.priority_plan_refs}
// after fail-closed validation: value must be an EPC-* ID and the epic must exist.
// Empty priority_plan_refs yields an empty $in set (empty result, not an error).
// Call remapEpicFilterForKind when listing priority_plan so the filter matches by id instead.
func applyEpicFilterFlag(cmd *cobra.Command, proc *cli.Processor, filters map[string]any) error {
	if cmd == nil || proc == nil || filters == nil || cmd.Flags().Lookup(bldr_cli_cmd_v1.FlagObjectListEpic) == nil {
		return nil
	}
	raw, err := cmd.Flags().GetString(bldr_cli_cmd_v1.FlagObjectListEpic)
	if err != nil {
		return err
	}
	epicID := strings.TrimSpace(raw)
	if epicID == emptyValue {
		return nil
	}
	if !strings.HasPrefix(epicID, epicFilterIDPrefix) {
		return errfmt.Errorf("invalid --epic value %q: expected an epic ID (%s*)", epicID, epicFilterIDPrefix)
	}
	epic, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), epicID)
	if err != nil {
		if storage.IsObjectNotFound(err) {
			return errfmt.Errorf("unknown --epic %s: epic not found", epicID)
		}
		return errfmt.Errorf("failed to validate --epic %s: %w", epicID, err)
	}
	if objects.GetString(epic, objects.FieldKeyKind) != objects.KindEpic {
		return errfmt.Errorf("unknown --epic %s: epic not found", epicID)
	}
	planRefs := normalizeEpicPriorityPlanRefs(koi.GetStringSlice(epic, objects.FieldKeyPriorityPlanRefs))
	applyEpicPlanRefFilter(filters, planRefs)
	return nil
}

// applyEpicPlanRefFilter encodes epic priority_plan_refs into list filters.
// Kernel *_ref matching supports scalar equality (and $or of scalars); $in on
// priority_plan_ref does not membership-match singular refs, so we avoid it here.
func applyEpicPlanRefFilter(filters map[string]any, planRefs []string) {
	switch len(planRefs) {
	case 0:
		// Empty $in matches nothing (fail-open on unknown would be wrong; empty refs → empty set).
		filters[objects.FieldKeyPriorityPlanRef] = map[string]any{string(storage.OpIn): []string{}}
	case 1:
		filters[objects.FieldKeyPriorityPlanRef] = planRefs[0]
	default:
		conditions := make([]map[string]any, 0, len(planRefs))
		for _, ref := range planRefs {
			conditions = append(conditions, map[string]any{objects.FieldKeyPriorityPlanRef: ref})
		}
		filters["$or"] = conditions
	}
}

// normalizeEpicPriorityPlanRefs trims, drops empties, and deduplicates while preserving order.
func normalizeEpicPriorityPlanRefs(raw []string) []string {
	if len(raw) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, ref := range raw {
		trimmed := strings.TrimSpace(ref)
		if trimmed == emptyValue {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// remapEpicFilterForKind rewrites an epic-derived priority_plan_ref filter to id
// when listing priority_plan objects (which do not carry scalar priority_plan_ref).
// Only runs when --epic is set so --plan / manual priority_plan_ref filters stay untouched.
func remapEpicFilterForKind(cmd *cobra.Command, kind string, filters map[string]any) {
	if cmd == nil || filters == nil || kind != objects.KindPriorityPlan {
		return
	}
	if cmd.Flags().Lookup(bldr_cli_cmd_v1.FlagObjectListEpic) == nil {
		return
	}
	raw, err := cmd.Flags().GetString(bldr_cli_cmd_v1.FlagObjectListEpic)
	if err != nil || strings.TrimSpace(raw) == emptyValue {
		return
	}
	planRefs, ok := extractEpicPlanRefsFromFilters(filters)
	if !ok {
		return
	}
	delete(filters, objects.FieldKeyPriorityPlanRef)
	delete(filters, "$or")
	switch len(planRefs) {
	case 0:
		filters[objects.FieldKeyID] = map[string]any{string(storage.OpIn): []string{}}
	case 1:
		filters[objects.FieldKeyID] = planRefs[0]
	default:
		filters[objects.FieldKeyID] = map[string]any{string(storage.OpIn): planRefs}
	}
}

// extractEpicPlanRefsFromFilters recovers plan IDs from epic-encoded filters.
// ok is false when no epic-shaped priority_plan_ref / $or encoding is present.
func extractEpicPlanRefsFromFilters(filters map[string]any) ([]string, bool) {
	if raw, ok := filters[objects.FieldKeyPriorityPlanRef]; ok {
		switch v := raw.(type) {
		case string:
			if strings.TrimSpace(v) == emptyValue {
				return []string{}, true
			}
			return []string{v}, true
		case map[string]any:
			if inVal, ok := v[string(storage.OpIn)]; ok {
				return normalizeEpicPriorityPlanRefs(stringSliceFromAny(inVal)), true
			}
		}
	}
	if orRaw, ok := filters["$or"]; ok {
		var refs []string
		switch orList := orRaw.(type) {
		case []map[string]any:
			for _, sub := range orList {
				if s, ok := sub[objects.FieldKeyPriorityPlanRef].(string); ok {
					refs = append(refs, s)
				}
			}
		case []any:
			for _, item := range orList {
				sub, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if s, ok := sub[objects.FieldKeyPriorityPlanRef].(string); ok {
					refs = append(refs, s)
				}
			}
		}
		if len(refs) > 0 {
			return normalizeEpicPriorityPlanRefs(refs), true
		}
	}
	return nil, false
}

func stringSliceFromAny(v any) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

// applySortDescFlag translates --sort-desc into flags.SortAsc = false,
// rejecting conflicting explicit --sort-asc=true combined with --sort-desc=true.
func applySortDescFlag(cmd *cobra.Command, flags *ListFlags) error {
	if cmd == nil || flags == nil || cmd.Flags().Lookup(bldr_cli_cmd_v1.FlagObjectListSortDesc) == nil {
		return nil
	}
	sortDesc, err := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagObjectListSortDesc)
	if err != nil {
		return err
	}
	if !sortDesc {
		return nil
	}
	if cmd.Flags().Changed(listFlagSortAsc) && flags.SortAsc {
		return errfmt.Errorf("conflicting sort flags: cannot specify both --sort-asc=true and --sort-desc")
	}
	flags.SortAsc = false
	return nil
}

// buildListFilter builds a ListFilter from flags and kind using shared utilities.
// When the user omits --limit (flags.Limit == 0), we force filter.Limit to 0 so storage returns the full list
// regardless of storage context (MaxPageSize/DefaultPageSize).
func buildListFilter(kind string, flags *ListFlags, storageCtx *storage.StorageContext) storage.ListFilter {
	filterData := clipkg.BuildListFilterData(kind, flags, storageCtx.MaxPageSize)
	limit := filterData["limit"].(int)
	if flags.Limit == 0 {
		limit = 0
	}
	fields, _ := filterData["fields"].([]string)

	return storage.ListFilter{
		Kind:    filterData[objects.FieldKeyKind].(string),
		Filters: filterData["filters"].(map[string]any),
		SortBy:  filterData["sort_by"].(string),
		SortAsc: filterData["sort_asc"].(bool),
		Offset:  filterData["offset"].(int),
		Limit:   limit,
		GroupBy: filterData["group_by"].(string),
		Fields:  fields,
	}
}

// listTableFieldOrder returns column order for table output when --fields is set (matches storage list projection ordering).
func listTableFieldOrder(flags *ListFlags) []string {
	if flags == nil || len(flags.Fields) == 0 {
		return nil
	}
	names := objects.ListProjectionFieldNames(flags.Fields, flags.SortBy)
	names = objects.ListProjectionFieldNames(names, flags.GroupBy)
	return names
}

// calculateEffectiveLimitFromContext calculates effective limit for list commands.
// When the user omits --limit (flagLimit 0), returns 0 so cacheable lists get the full cached set.
func calculateEffectiveLimitFromContext(flagLimit int, storageCtx *storage.StorageContext) int {
	if flagLimit == 0 {
		return 0
	}
	return clipkg.BuildListFilterData("", &clipkg.QueryFlags{Limit: flagLimit}, storageCtx.MaxPageSize)["limit"].(int)
}

// outputListResults outputs list results based on format.
// When tableFieldOrder is non-empty (user specified --fields), table columns match that projection order.
func outputListResults(cmd *cobra.Command, proc *cli.Processor, result *storage.QueryResult, kind, groupBy string, countOnly bool, tableFieldOrder []string) error {
	format := proc.Format()

	if countOnly {
		countResult := &clipkg.CountResult{
			Objects: result.Objects,
			Groups:  result.Groups,
			Meta:    result.Meta,
		}
		data, err := clipkg.OutputCount(countResult, string(format), kind, groupBy)
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, data)
	}

	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return outputListStructured(cmd, result)
	case cli.FormatTable:
		if kind == emptyValue {
			return outputListTableGroupedByKind(cmd, result, tableFieldOrder)
		}
		return outputListTable(cmd, result, kind, groupBy, tableFieldOrder)
	default:
		if kind == emptyValue {
			return outputListTableGroupedByKind(cmd, result, tableFieldOrder)
		}
		return outputListTable(cmd, result, kind, groupBy, tableFieldOrder)
	}
}
