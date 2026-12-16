package storage

import (
	"context"
	"sort"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

// ConflictPolicy controls how selective object import handles IDs that already exist in the target kernel.
type ConflictPolicy string

const (
	// ConflictPolicyOverwrite replaces existing objects in the target kernel (default for backwards compatibility).
	ConflictPolicyOverwrite ConflictPolicy = "overwrite"
	// ConflictPolicySkip preserves existing objects in the target kernel and only creates missing ones.
	ConflictPolicySkip ConflictPolicy = "skip"
	// ConflictPolicyError aborts the import without mutating target objects if any incoming ID already exists.
	ConflictPolicyError ConflictPolicy = "error"
)

// ParseConflictPolicy validates and normalizes a conflict policy string.
// An empty string defaults to ConflictPolicyOverwrite.
func ParseConflictPolicy(raw string) (ConflictPolicy, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	switch normalized {
	case "", string(ConflictPolicyOverwrite):
		return ConflictPolicyOverwrite, nil
	case string(ConflictPolicySkip):
		return ConflictPolicySkip, nil
	case string(ConflictPolicyError):
		return ConflictPolicyError, nil
	default:
		return "", errfmt.Errorf("invalid conflict policy %q (must be one of: skip, overwrite, error)", raw)
	}
}

// ImportAction classifies the planned operation for an incoming object.
type ImportAction string

const (
	ImportActionCreate   ImportAction = "create"
	ImportActionUpdate   ImportAction = "update"
	ImportActionSkip     ImportAction = "skip"
	ImportActionConflict ImportAction = "conflict"
)

// ImportPlanItem describes the planned disposition of a single object in a selective import.
type ImportPlanItem struct {
	ID     string       `json:"id" yaml:"id"`
	Kind   string       `json:"kind" yaml:"kind"`
	Action ImportAction `json:"action" yaml:"action"`
	Reason string       `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// MissingRefDiagnostic identifies an unresolved external reference and the incoming objects that depend on it.
type MissingRefDiagnostic struct {
	RefID        string   `json:"ref_id" yaml:"ref_id"`
	ReferencedBy []string `json:"referenced_by" yaml:"referenced_by"`
}

// SelectiveImportPlan is a deterministic dry-run preview and execution plan for selective object import.
type SelectiveImportPlan struct {
	Policy                ConflictPolicy         `json:"policy" yaml:"policy"`
	TotalInput            int                    `json:"total_input" yaml:"total_input"`
	Created               []string               `json:"created" yaml:"created"`
	Updated               []string               `json:"updated" yaml:"updated"`
	Skipped               []string               `json:"skipped" yaml:"skipped"`
	Conflicts             []string               `json:"conflicts,omitempty" yaml:"conflicts,omitempty"`
	InvalidCount          int                    `json:"invalid_count,omitempty" yaml:"invalid_count,omitempty"`
	ResolvedInTargetRefs  []string               `json:"resolved_in_target_refs,omitempty" yaml:"resolved_in_target_refs,omitempty"`
	MissingRefs           []string               `json:"missing_refs,omitempty" yaml:"missing_refs,omitempty"`
	MissingRefDiagnostics []MissingRefDiagnostic `json:"missing_ref_diagnostics,omitempty" yaml:"missing_ref_diagnostics,omitempty"`
	Items                 []ImportPlanItem       `json:"items,omitempty" yaml:"items,omitempty"`
	// ObjectsToApply holds the deterministic subset of incoming objects to write (created + updated).
	ObjectsToApply []map[string]any `json:"-" yaml:"-"`
}

// HasConflicts reports whether the plan encountered target collisions under ConflictPolicyError.
func (p *SelectiveImportPlan) HasConflicts() bool {
	return p != nil && len(p.Conflicts) > 0
}

// ConflictError returns an error if ConflictPolicyError detected one or more existing IDs in the target kernel.
func (p *SelectiveImportPlan) ConflictError() error {
	if p == nil || p.Policy != ConflictPolicyError || len(p.Conflicts) == 0 {
		return nil
	}
	return errfmt.Errorf(
		"selective import aborted by conflict policy %q: %d object(s) already exist in target kernel: %s",
		p.Policy,
		len(p.Conflicts),
		strings.Join(p.Conflicts, ", "),
	)
}

// PlanSelectiveImport inspects incoming snapshot objects against target storage and produces a deterministic
// dry-run plan with created/updated/skipped/conflict ID lists and target-aware missing-reference diagnostics.
// It never mutates target storage.
func PlanSelectiveImport(
	ctx context.Context,
	target ObjectStorageProvider,
	incoming []map[string]any,
	policy ConflictPolicy,
) (*SelectiveImportPlan, error) {
	parsedPolicy, err := ParseConflictPolicy(string(policy))
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, errfmt.Errorf("target storage provider is required for selective import planning")
	}

	plan := &SelectiveImportPlan{
		Policy:     parsedPolicy,
		TotalInput: len(incoming),
		Created:    []string{},
		Updated:    []string{},
		Skipped:    []string{},
	}
	if len(incoming) == 0 {
		return plan, nil
	}

	byID, idOrder, invalidCount := deduplicateIncomingObjects(incoming)
	plan.InvalidCount = invalidCount

	secCtx := pkgctx.NewSystemSecurityContext()
	if err := classifyIncomingObjects(ctx, target, secCtx, byID, idOrder, parsedPolicy, plan); err != nil {
		return nil, err
	}
	if err := diagnoseSelectiveImportReferences(ctx, target, secCtx, byID, idOrder, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func deduplicateIncomingObjects(incoming []map[string]any) (map[string]map[string]any, []string, int) {
	byID := make(map[string]map[string]any, len(incoming))
	idOrder := make([]string, 0, len(incoming))
	invalidCount := 0
	for _, obj := range incoming {
		if obj == nil {
			invalidCount++
			continue
		}
		id, okID := obj[objects.FieldKeyID].(string)
		kind, okKind := obj[objects.FieldKeyKind].(string)
		if !okID || strings.TrimSpace(id) == "" || !okKind || strings.TrimSpace(kind) == "" {
			invalidCount++
			continue
		}
		if _, seen := byID[id]; !seen {
			idOrder = append(idOrder, id)
		}
		byID[id] = obj
	}
	sort.Strings(idOrder)
	return byID, idOrder, invalidCount
}

func classifyIncomingObjects(
	ctx context.Context,
	target ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	byID map[string]map[string]any,
	idOrder []string,
	parsedPolicy ConflictPolicy,
	plan *SelectiveImportPlan,
) error {
	plan.Items = make([]ImportPlanItem, 0, len(idOrder))
	plan.ObjectsToApply = make([]map[string]any, 0, len(idOrder))

	for _, id := range idOrder {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		obj := byID[id]
		kind, _ := obj[objects.FieldKeyKind].(string)

		existing, readErr := target.Read(ctx, secCtx, id)
		if readErr != nil || existing == nil {
			plan.Created = append(plan.Created, id)
			plan.ObjectsToApply = append(plan.ObjectsToApply, obj)
			plan.Items = append(plan.Items, ImportPlanItem{ID: id, Kind: kind, Action: ImportActionCreate})
			continue
		}

		switch parsedPolicy {
		case ConflictPolicySkip:
			plan.Skipped = append(plan.Skipped, id)
			plan.Items = append(plan.Items, ImportPlanItem{
				ID:     id,
				Kind:   kind,
				Action: ImportActionSkip,
				Reason: "already exists in target kernel",
			})
		case ConflictPolicyOverwrite:
			plan.Updated = append(plan.Updated, id)
			plan.ObjectsToApply = append(plan.ObjectsToApply, obj)
			plan.Items = append(plan.Items, ImportPlanItem{
				ID:     id,
				Kind:   kind,
				Action: ImportActionUpdate,
				Reason: "overwrite existing object in target kernel",
			})
		case ConflictPolicyError:
			plan.Conflicts = append(plan.Conflicts, id)
			plan.Items = append(plan.Items, ImportPlanItem{
				ID:     id,
				Kind:   kind,
				Action: ImportActionConflict,
				Reason: "already exists in target kernel (policy=error)",
			})
		}
	}
	return nil
}

func diagnoseSelectiveImportReferences(
	ctx context.Context,
	target ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	byID map[string]map[string]any,
	idOrder []string,
	plan *SelectiveImportPlan,
) error {
	resolvedTargetSet := make(map[string]bool)
	missingRefSources := make(map[string]map[string]bool)
	targetReadCache := make(map[string]bool)

	for _, sourceID := range idOrder {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		for _, refID := range GetReferencedObjectIDs(byID[sourceID]) {
			if refID == "" || refID == sourceID {
				continue
			}
			if _, inSnapshot := byID[refID]; inSnapshot {
				continue
			}
			existsInTarget, cached := targetReadCache[refID]
			if !cached {
				targetObj, rErr := target.Read(ctx, secCtx, refID)
				existsInTarget = rErr == nil && targetObj != nil
				targetReadCache[refID] = existsInTarget
			}
			if existsInTarget {
				resolvedTargetSet[refID] = true
				continue
			}
			if missingRefSources[refID] == nil {
				missingRefSources[refID] = make(map[string]bool)
			}
			missingRefSources[refID][sourceID] = true
		}
	}

	if len(resolvedTargetSet) > 0 {
		plan.ResolvedInTargetRefs = sortedMapKeys(resolvedTargetSet)
	}
	if len(missingRefSources) > 0 {
		plan.MissingRefs = make([]string, 0, len(missingRefSources))
		for refID := range missingRefSources {
			plan.MissingRefs = append(plan.MissingRefs, refID)
		}
		sort.Strings(plan.MissingRefs)

		plan.MissingRefDiagnostics = make([]MissingRefDiagnostic, 0, len(plan.MissingRefs))
		for _, refID := range plan.MissingRefs {
			plan.MissingRefDiagnostics = append(plan.MissingRefDiagnostics, MissingRefDiagnostic{
				RefID:        refID,
				ReferencedBy: sortedMapKeys(missingRefSources[refID]),
			})
		}
	}
	return nil
}

func sortedMapKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
