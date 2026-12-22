package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/objects"
)

// FieldCompletionCandidate represents a single completion suggestion for a field,
// including a concise, human-readable constraint summary (for display alongside
// the flag/field name in shell completion).
type FieldCompletionCandidate struct {
	Name        string // field name
	Description string // constraint/trait summary (enum values, ranges, formats, etc.)
}

// BuildFieldCompletionCandidates builds completion candidates for a given kind and
// filter function over SpecFieldSummary (e.g. groupable/filterable/sortable). The
// index is expected to be preloaded (e.g. via TryLoadSpecIndexForProjectRoot).
func BuildFieldCompletionCandidates(
	index *objects.SpecIndex,
	kind string,
	filter func(objects.SpecFieldSummary) bool,
) []FieldCompletionCandidate {
	if index == nil || kind == emptyValue || filter == nil {
		return nil
	}

	ks, ok := index.GetKindSummary(kind)
	if !ok {
		return nil
	}

	candidates := make([]FieldCompletionCandidate, 0, len(ks.Fields))
	for _, f := range ks.Fields {
		if !filter(f) {
			continue
		}
		candidates = append(candidates, FieldCompletionCandidate{
			Name:        f.Name,
			Description: formatFieldSummary(f),
		})
	}
	return candidates
}

// BuildEnumValueCompletions builds completion values for a specific enum-like field
// on a kind, filtering by a value prefix. It returns the raw enum values; callers
// are responsible for adding any field/operator prefix (e.g. "status=").
func BuildEnumValueCompletions(
	index *objects.SpecIndex,
	kind string,
	fieldName string,
	valuePrefix string,
) []string {
	if index == nil || kind == emptyValue || fieldName == emptyValue {
		return nil
	}

	ks, ok := index.GetKindSummary(kind)
	if !ok {
		return nil
	}

	for _, f := range ks.Fields {
		if f.Name != fieldName || len(f.EnumValues) == 0 {
			continue
		}
		out := make([]string, 0, len(f.EnumValues))
		for _, v := range f.EnumValues {
			if valuePrefix == emptyValue || strings.HasPrefix(v, valuePrefix) {
				out = append(out, v)
			}
		}
		return out
	}

	return nil
}

// formatFieldSummary renders a concise, single-line description for a field, using
// trait and validation hints from SpecFieldSummary. This is intentionally compact;
// callers can include it as the "description" alongside the field name in completion.
func formatFieldSummary(f objects.SpecFieldSummary) string {
	parts := make([]string, 0, 4)

	// Type / semantic kind.
	if f.SemanticType != emptyValue {
		parts = append(parts, f.SemanticType)
	} else if f.Type != emptyValue {
		parts = append(parts, f.Type)
	}

	// Enum values: show a short sample.
	if len(f.EnumValues) > 0 {
		max := 3
		if len(f.EnumValues) < max {
			max = len(f.EnumValues)
		}
		preview := f.EnumValues[:max]
		if len(f.EnumValues) > max {
			parts = append(parts, fmt.Sprintf("enum: %v, ...", preview))
		} else {
			parts = append(parts, fmt.Sprintf("enum: %v", preview))
		}
	}

	// Numeric ranges.
	if f.Numeric && (f.MinValue != 0 || f.MaxValue != 0) {
		switch {
		case f.MinValue != 0 && f.MaxValue != 0:
			parts = append(parts, fmt.Sprintf("%g–%g", f.MinValue, f.MaxValue))
		case f.MinValue != 0:
			parts = append(parts, fmt.Sprintf(">= %g", f.MinValue))
		case f.MaxValue != 0:
			parts = append(parts, fmt.Sprintf("<= %g", f.MaxValue))
		}
	}

	// Length hints.
	if f.MaxLength > 0 {
		if f.MinLength > 0 {
			parts = append(parts, fmt.Sprintf("len %d–%d", f.MinLength, f.MaxLength))
		} else {
			parts = append(parts, fmt.Sprintf("max %d chars", f.MaxLength))
		}
	} else if f.MinLength > 0 {
		parts = append(parts, fmt.Sprintf("min %d chars", f.MinLength))
	}
	if f.DisplayLength > 0 {
		parts = append(parts, fmt.Sprintf("display width %d", f.DisplayLength))
	}

	// Time/date formats.
	if f.Format != emptyValue && (f.TimeLike || f.DateLike || f.SemanticType == "timestamp" || f.SemanticType == "date") {
		parts = append(parts, f.Format)
	}

	// Fallback: join traits if nothing else was added.
	if len(parts) == 0 && len(f.Traits) > 0 {
		parts = append(parts, fmt.Sprintf("traits: %v", f.Traits))
	}

	return strings.Join(parts, ", ")
}

// SetKindAnnotationTree records kind under each annotation key on cmd and its direct subcommands.
func SetKindAnnotationTree(cmd *cobra.Command, kind string, keys ...string) {
	if cmd == nil {
		return
	}
	setKeys := func(target *cobra.Command) {
		if target.Annotations == nil {
			target.Annotations = make(map[string]string)
		}
		for _, k := range keys {
			target.Annotations[k] = kind
		}
	}
	setKeys(cmd)
	for _, child := range cmd.Commands() {
		setKeys(child)
	}
}

// ResolveKindArgFromCommand extracts the kind argument from command/parent annotations
// or from the command path when the first segment matches any of allowedRoots.
func ResolveKindArgFromCommand(cmd *cobra.Command, allowedRoots ...string) string {
	if cmd == nil {
		return ""
	}
	if kindVal, ok := cmd.Annotations[objects.FieldKeyKind]; ok && kindVal != emptyValue {
		return kindVal
	}
	if parent := cmd.Parent(); parent != nil {
		if kindVal, ok := parent.Annotations[objects.FieldKeyKind]; ok && kindVal != emptyValue {
			return kindVal
		}
	}
	cmdPath := strings.Split(cmd.CommandPath(), " ")
	if len(cmdPath) >= 3 {
		for _, root := range allowedRoots {
			if cmdPath[0] == root {
				return cmdPath[1]
			}
		}
	}
	return ""
}

// CompleteObjectKinds provides Cobra shell completion for registered object kinds.
func CompleteObjectKinds(args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	registry := objects.GetGlobalFieldRegistry()
	if err := registry.LoadFields(); err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	kinds, err := registry.GetAllKinds()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	var matches []string
	for _, kind := range kinds {
		if len(args) == 0 && (toComplete == emptyValue || strings.HasPrefix(kind, toComplete)) {
			matches = append(matches, kind)
		}
	}

	return matches, cobra.ShellCompDirectiveNoFileComp
}

// FormatFieldCompletionCandidates formats candidates as Cobra "value\tdescription" strings.
func FormatFieldCompletionCandidates(candidates []FieldCompletionCandidate, valuePrefix string) []string {
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		val := valuePrefix + c.Name
		if c.Description != emptyValue {
			out = append(out, fmt.Sprintf("%s\t%s", val, c.Description))
		} else {
			out = append(out, val)
		}
	}
	return out
}

func loadSpecIndexForCompletion(projectRoot, kind string) *objects.SpecIndex {
	if kind == emptyValue {
		return nil
	}
	return objects.TryLoadSpecIndexForProjectRoot(projectRoot)
}

// CompleteFieldsForKind suggests fields for kind matching predicate using the project's spec index.
func CompleteFieldsForKind(projectRoot, kind string, predicate func(objects.SpecFieldSummary) bool) ([]string, cobra.ShellCompDirective) {
	idx := loadSpecIndexForCompletion(projectRoot, kind)
	if idx == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	candidates := BuildFieldCompletionCandidates(idx, objects.GetCanonicalKind(kind), predicate)
	return FormatFieldCompletionCandidates(candidates, ""), cobra.ShellCompDirectiveNoFileComp
}

// CompleteFilterFieldForKind suggests filterable field names or enum values for --filter flags.
func CompleteFilterFieldForKind(projectRoot, kind, toComplete string) ([]string, cobra.ShellCompDirective) {
	idx := loadSpecIndexForCompletion(projectRoot, kind)
	if idx == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	sepIdx := strings.IndexAny(toComplete, "=:")
	if sepIdx >= 0 {
		fieldName := toComplete[:sepIdx]
		valuePrefix := ""
		if sepIdx+1 < len(toComplete) {
			valuePrefix = toComplete[sepIdx+1:]
		}
		enumValues := BuildEnumValueCompletions(idx, objects.GetCanonicalKind(kind), fieldName, valuePrefix)
		if len(enumValues) > 0 {
			suggestions := make([]string, 0, len(enumValues))
			sep := string(toComplete[sepIdx])
			for _, v := range enumValues {
				suggestions = append(suggestions, fmt.Sprintf("%s%s%s", fieldName, sep, v))
			}
			return suggestions, cobra.ShellCompDirectiveNoFileComp
		}
	}

	prefix := toComplete
	if sepIdx >= 0 {
		prefix = toComplete[:sepIdx]
	}

	candidates := BuildFieldCompletionCandidates(idx, objects.GetCanonicalKind(kind), func(f objects.SpecFieldSummary) bool {
		return f.Filterable && (prefix == emptyValue || strings.HasPrefix(f.Name, prefix))
	})
	return FormatFieldCompletionCandidates(candidates, ""), cobra.ShellCompDirectiveNoFileComp
}

// CompleteProjectFieldsForKind suggests comma-separated projection field names for --fields.
func CompleteProjectFieldsForKind(projectRoot, kind, toComplete string) ([]string, cobra.ShellCompDirective) {
	canonical := objects.GetCanonicalKind(kind)
	idx := loadSpecIndexForCompletion(projectRoot, canonical)
	if idx == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	before := ""
	prefix := toComplete
	if i := strings.LastIndex(toComplete, ","); i >= 0 {
		before = toComplete[:i+1]
		prefix = strings.TrimSpace(toComplete[i+1:])
	}
	candidates := BuildFieldCompletionCandidates(idx, canonical, func(f objects.SpecFieldSummary) bool {
		return prefix == emptyValue || strings.HasPrefix(f.Name, prefix)
	})
	return FormatFieldCompletionCandidates(candidates, before), cobra.ShellCompDirectiveNoFileComp
}

// ResolveKindForCompletion determines the active object kind for a completion callback.
func ResolveKindForCompletion(cmd *cobra.Command, args []string, allowedRoots []string, extraAnnotationKeys ...string) string {
	if cmd != nil {
		if k, err := cmd.Flags().GetString("kind"); err == nil && strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
		for _, key := range extraAnnotationKeys {
			if k, ok := cmd.Annotations[key]; ok && k != emptyValue {
				return k
			}
		}
		if k := ResolveKindArgFromCommand(cmd, allowedRoots...); k != emptyValue {
			return k
		}
	}
	if len(args) > 0 {
		return args[0]
	}
	return ""
}
