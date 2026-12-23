package objects

// Clone returns a deep copy of the ParsedObject, safe for modification
func (p *ParsedObject) Clone() *ParsedObject {
	if p == nil {
		return nil
	}

	clone := &ParsedObject{
		ID:            p.ID,
		Kind:          p.Kind,
		NamespaceID:   p.NamespaceID,
		Status:        p.Status,
		Title:         p.Title,
		Category:      p.Category,
		Priority:      p.Priority,
		SchemaVersion: p.SchemaVersion,
		TargetKind:    p.TargetKind,
		TargetID:      p.TargetID,
		Operation:     p.Operation,
		Severity:      p.Severity,
		CreatedAt:     p.CreatedAt,
		UpdatedAt:     p.UpdatedAt,
	}

	// Deep clone Raw map (recursive for nested maps and slices)
	if p.Raw != nil {
		clone.Raw = DeepCloneMap(p.Raw)
	}

	// Clone slices
	if p.StatusHistory != nil {
		clone.StatusHistory = make([]StatusHistoryEntry, len(p.StatusHistory))
		copy(clone.StatusHistory, p.StatusHistory)
	}
	if p.ChangeLog != nil {
		clone.ChangeLog = make([]ChangeLogEntry, len(p.ChangeLog))
		copy(clone.ChangeLog, p.ChangeLog)
	}

	// String slices
	clone.GoalRefs = cloneStringSlice(p.GoalRefs)
	clone.MilestoneRefs = cloneStringSlice(p.MilestoneRefs)
	clone.RequirementRefs = cloneStringSlice(p.RequirementRefs)
	clone.WorkstreamRefs = cloneStringSlice(p.WorkstreamRefs)
	clone.BacklogItemRefs = cloneStringSlice(p.BacklogItemRefs)
	clone.CriteriaRefs = cloneStringSlice(p.CriteriaRefs)
	clone.TestCaseRefs = cloneStringSlice(p.TestCaseRefs)
	clone.DocEntryRefs = cloneStringSlice(p.DocEntryRefs)
	clone.Artifacts = cloneStringSlice(p.Artifacts)
	clone.Dependencies = cloneStringSlice(p.Dependencies)
	clone.Stakeholders = cloneStringSlice(p.Stakeholders)
	clone.Questions = cloneStringSlice(p.Questions)

	return clone
}

func cloneStringSlice(s []string) []string {
	if s == nil {
		return nil
	}
	c := make([]string, len(s))
	copy(c, s)
	return c
}

// DeepCloneMap returns a deep copy of m, recursively cloning nested maps and slices
// so concurrent readers and writers cannot race on shared backing containers.
// Returns nil when m is nil.
func DeepCloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCloneValue(v)
	}
	return out
}

func deepCloneValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return DeepCloneMap(typed)
	case map[string]string:
		if typed == nil {
			return nil
		}
		out := make(map[string]string, len(typed))
		for k, val := range typed {
			out[k] = val
		}
		return out
	case map[any]any:
		if typed == nil {
			return nil
		}
		out := make(map[any]any, len(typed))
		for k, val := range typed {
			out[k] = deepCloneValue(val)
		}
		return out
	case []any:
		if typed == nil {
			return nil
		}
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = deepCloneValue(elem)
		}
		return out
	case []string:
		return cloneStringSlice(typed)
	case []byte:
		if typed == nil {
			return nil
		}
		out := make([]byte, len(typed))
		copy(out, typed)
		return out
	case []map[string]any:
		if typed == nil {
			return nil
		}
		out := make([]map[string]any, len(typed))
		for i, elem := range typed {
			out[i] = DeepCloneMap(elem)
		}
		return out
	default:
		return v
	}
}
