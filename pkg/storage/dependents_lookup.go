package storage

import (
	"context"
	"sort"
	"strings"
	"sync"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// ReferenceDependencyRegistry maps target kinds to candidate kinds that can hold reference links pointing to them.
type ReferenceDependencyRegistry struct {
	mu           sync.RWMutex
	targetToDeps map[string][]string
}

var (
	globalReferenceDependencyRegistry *ReferenceDependencyRegistry
	referenceDependencyRegistryOnce   sync.Once
)

// GetGlobalReferenceDependencyRegistry returns the singleton registry of reference dependency relations.
func GetGlobalReferenceDependencyRegistry() *ReferenceDependencyRegistry {
	referenceDependencyRegistryOnce.Do(func() {
		globalReferenceDependencyRegistry = NewReferenceDependencyRegistry()
	})
	return globalReferenceDependencyRegistry
}

// NewReferenceDependencyRegistry creates a new reference dependency registry seeded with canonical ontology graph edges.
func NewReferenceDependencyRegistry() *ReferenceDependencyRegistry {
	r := &ReferenceDependencyRegistry{
		targetToDeps: make(map[string][]string),
	}
	// Seed canonical ontology reference edges
	r.Register(objects.KindPriorityPlan, objects.KindBacklogItem, objects.KindMilestone, objects.KindAgentTask)
	r.Register(objects.KindCriteria, objects.KindTestCase, "qa_success", objects.KindBacklogItem, objects.KindRequirement)
	r.Register(objects.KindRequirement, objects.KindCriteria, objects.KindTestCase, objects.KindBacklogItem)
	r.Register(objects.KindMilestone, objects.KindBacklogItem, objects.KindPriorityPlan)
	r.Register(objects.KindBacklogItem, objects.KindAgentTask, objects.KindCodeReference, "qa_success")
	r.Register(objects.KindGoal, objects.KindStrategicPlan, objects.KindPriorityPlan, objects.KindBacklogItem)
	r.Register(objects.KindPersona, objects.KindAgentTask, objects.KindAgentFeed)
	r.Register(objects.KindAgentSkill, objects.KindPersona)
	return r
}

// Register registers referencing kinds for a target kind.
func (r *ReferenceDependencyRegistry) Register(targetKind string, referencingKinds ...string) {
	if targetKind == "" || len(referencingKinds) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := make(map[string]struct{}, len(r.targetToDeps[targetKind]))
	for _, k := range r.targetToDeps[targetKind] {
		existing[k] = struct{}{}
	}
	for _, k := range referencingKinds {
		if k == "" {
			continue
		}
		if _, ok := existing[k]; !ok {
			existing[k] = struct{}{}
			r.targetToDeps[targetKind] = append(r.targetToDeps[targetKind], k)
		}
	}
}

// GetReferencingKinds returns the kinds that can reference targetKind.
func (r *ReferenceDependencyRegistry) GetReferencingKinds(targetKind string) []string {
	if r == nil || targetKind == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.targetToDeps[targetKind]...)
}

// InferKindFromID attempts to determine the object kind from an object ID's prefix or namespace.
func InferKindFromID(id string) string {
	if id == "" {
		return ""
	}
	// Check namespace format (e.g., "zqk:kernel:criteria:CRIT-001" or "criteria:CRIT-001")
	if parsed := validation.ParseNamespace(id); parsed != nil && parsed.ObjectType != "" {
		return parsed.ObjectType
	}
	// Check configured ID prefixes
	cfg := validation.GetGlobalIDPrefixesConfig()
	if cfg != nil && len(cfg.KindToPrefixes) > 0 {
		upperID := strings.ToUpper(id)
		for kind, prefixes := range cfg.KindToPrefixes {
			for _, p := range prefixes {
				if p != "" && strings.HasPrefix(upperID, strings.ToUpper(p)) {
					return kind
				}
			}
		}
	}
	return ""
}

func resolveReverseReferenceIndexForDependents(sp ObjectStorageProvider) (*FileObjectStorage, *ReverseReferenceIndex, bool) {
	f := UnwrapToFileObjectStorage(sp)
	if f != nil && f.projectRoot != emptyValue {
		if reverseReferenceBoundProjectRoot() == emptyValue {
			BindReverseReferenceIndexProjectRoot(f.projectRoot)
		}
		revIndex := GetReverseReferenceIndexForProject(f.projectRoot)
		ensureReverseReferenceIndexLoadedForIndex(revIndex, f.projectRoot)
		// Project-scoped index holds live in-memory CUD references for this root even
		// before the 250ms persist debounce has written reverse-reference-index.json.
		return f, revIndex, true
	}
	if root := reverseReferenceBoundProjectRoot(); root != emptyValue {
		ensureReverseReferenceIndexLoaded(root)
	}
	return f, GetGlobalReverseReferenceIndex(), false
}

func appendDraftPlaneDependentsForKind(f *FileObjectStorage, id, candKind string, seen map[string]struct{}, out []string, revIndex *ReverseReferenceIndex) []string {
	if f == nil || f.projectRoot == emptyValue {
		return out
	}
	draftIDs, err := ListObjectDraftPlaneIDs(f.projectRoot, candKind)
	if err != nil || len(draftIDs) == 0 {
		return out
	}
	for _, oid := range draftIDs {
		if oid == emptyValue {
			continue
		}
		if _, ok := seen[oid]; ok {
			continue
		}
		if casBackedObjectID(f.projectRoot, candKind, oid) {
			continue
		}
		obj, readErr := f.readObjectDraftPlane(candKind, oid)
		if readErr != nil || obj == nil {
			continue
		}
		if strings.EqualFold(objects.GetString(obj, objects.FieldKeyStatus), objects.ObjectStatusArchived) {
			continue
		}
		for _, refID := range GetReferencedObjectIDs(obj) {
			if refID == id {
				seen[oid] = struct{}{}
				out = append(out, oid)
				if revIndex != nil && shouldIndexInReverseReferenceIndexForProject(f.projectRoot, oid, obj) {
					revIndex.AddReference(oid, id)
				}
				break
			}
		}
	}
	return out
}

// DependentsForID returns one-level reverse dependents for id.
// Prefer the project-scoped in-memory reverse-reference index (loaded/persisted with CUD).
// When the project-scoped reverse-reference index is ready, avoid O(N^2) full-storage List
// scans and only augment with draft-plane children when the draft-plane directory exists.
// When the index is not ready (cold cache or mock storage), fall back to candidate-kind List scans.
func DependentsForID(ctx context.Context, sp ObjectStorageProvider, id string) []string {
	if id == "" || (ctx != nil && ctx.Err() != nil) {
		return nil
	}
	f, revIndex, allowUnreadyInMemory := resolveReverseReferenceIndexForDependents(sp)
	revReady := revIndex != nil && revIndex.IsReady()
	var deps []string
	if revIndex != nil && (revReady || (sp != nil && allowUnreadyInMemory)) {
		deps = revIndex.GetDependents(id)
	}
	seen := make(map[string]struct{}, len(deps))
	out := make([]string, 0, len(deps))
	for _, oid := range deps {
		if oid == "" {
			continue
		}
		if _, ok := seen[oid]; ok {
			continue
		}
		seen[oid] = struct{}{}
		out = append(out, oid)
	}
	if sp == nil {
		if !revReady {
			return nil
		}
		return out
	}

	targetKind := InferKindFromID(id)
	candidateKinds := GetGlobalReferenceDependencyRegistry().GetReferencingKinds(targetKind)
	if len(candidateKinds) == 0 {
		candidateKinds = objects.GetGlobalKindMapper().GetAllKinds()
	}

	// Fast path: when backed by FileObjectStorage with a ready reverse-reference index,
	// live CAS dependents are already indexed in O(1); only check draft-plane if present.
	if f != nil && revReady {
		if f.projectRoot != emptyValue && hasDraftPlaneRoot(f.projectRoot) {
			for _, candKind := range candidateKinds {
				if ctx != nil && ctx.Err() != nil {
					return out
				}
				out = appendDraftPlaneDependentsForKind(f, id, candKind, seen, out, revIndex)
			}
		}
		return out
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	for _, candKind := range candidateKinds {
		if ctx != nil && ctx.Err() != nil {
			return out
		}
		out = appendCASDependentsForKind(ctx, sp, secCtx, id, candKind, seen, out, revIndex)
		if f != nil {
			out = appendDraftPlaneDependentsForKind(f, id, candKind, seen, out, revIndex)
		}
	}

	if !revReady && len(out) == 0 && len(deps) == 0 {
		return nil
	}
	return out
}

func hasDraftPlaneRoot(projectRoot string) bool {
	if projectRoot == emptyValue {
		return false
	}
	info, err := fileutil.Stat(ObjectDraftPlaneRoot(projectRoot))
	return err == nil && info.IsDir()
}

func appendCASDependentsForKind(ctx context.Context, sp ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id, candKind string, seen map[string]struct{}, out []string, revIndex *ReverseReferenceIndex) []string {
	fields := candidateKindReferenceFields(candKind)
	res, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), ListFilter{
		Kind: candKind,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$ne": objects.ObjectStatusArchived,
			},
		},
		Fields: fields,
	})
	if err != nil || res == nil || len(res.Objects) == 0 {
		return out
	}
	for _, obj := range res.Objects {
		oid, _ := obj[objects.FieldKeyID].(string)
		if oid == "" {
			continue
		}
		if _, ok := seen[oid]; ok {
			continue
		}
		for _, refID := range GetReferencedObjectIDs(obj) {
			if refID == id {
				seen[oid] = struct{}{}
				out = append(out, oid)
				if revIndex != nil {
					projRoot := revIndex.ProjectRoot()
					if projRoot == emptyValue {
						if fs := UnwrapToFileObjectStorage(sp); fs != nil {
							projRoot = fs.projectRoot
						}
					}
					if shouldIndexInReverseReferenceIndexForProject(projRoot, oid, obj) {
						revIndex.AddReference(oid, id)
					}
				}
				break
			}
		}
	}
	return out
}

func candidateKindReferenceFields(kind string) []string {
	fieldSet := map[string]struct{}{
		objects.FieldKeyID:        {},
		objects.FieldKeyStatus:    {},
		objects.FieldKeyCreatedBy: {},
		objects.FieldKeyUpdatedBy: {},
		objects.FieldKeyAccountID: {},
	}
	fr := objects.GetGlobalFieldRegistry()
	if fr != nil {
		if kf, ok := fr.GetFieldsForKindIfLoaded(kind); ok && kf != nil {
			for _, f := range kf.AllFields {
				if strings.HasSuffix(f.Name, "_ref") || strings.HasSuffix(f.Name, "_refs") {
					fieldSet[f.Name] = struct{}{}
				}
			}
		}
	}
	// Fallback/standard reference fields to ensure safe coverage if registry isn't warmed
	for _, std := range []string{
		"criteria_ref", "criteria_refs",
		"requirement_ref", "requirement_refs",
		"priority_plan_ref", "priority_plan_refs",
		"strategic_plan_ref", "strategic_plan_refs",
		"milestone_ref", "milestone_refs",
		"goal_ref", "goal_refs",
		"backlog_item_ref", "backlog_item_refs",
		"agent_task_ref", "agent_task_refs",
		"persona_ref", "persona_refs",
		"workstream_ref", "workstream_refs",
		"pipeline_ref", "parent_ref", "child_refs",
	} {
		fieldSet[std] = struct{}{}
	}
	out := make([]string, 0, len(fieldSet))
	for f := range fieldSet {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// BindValidationLookups attaches storage-backed ObjectLookup, ObjectStatusLookup, and DependentsLookup to opts.
func BindValidationLookups(opts *validation.ValidationOptions, ctx context.Context, store ObjectStorageProvider, secCtx *pkgctx.SecurityContext) {
	if opts == nil || store == nil {
		return
	}
	opts.ObjectLookup = func(targetID string) (map[string]any, error) {
		if overlay := DryRunOverlayFromContext(ctx); overlay != nil {
			if overlay.Deleted[targetID] {
				return nil, ErrObjectNotFound
			}
			if obj, ok := overlay.Objects[targetID]; ok {
				return cloneDryRunMap(obj), nil
			}
		}
		return store.Read(ctx, secCtx, targetID)
	}
	opts.ObjectStatusLookup = func(targetID string) (string, error) {
		obj, err := opts.ObjectLookup(targetID)
		if err != nil {
			return "", err
		}
		status, _ := obj[objects.FieldKeyStatus].(string)
		return status, nil
	}
	opts.DependentsLookup = func(targetID string) []string {
		return DependentsForID(ctx, store, targetID)
	}
}

// ExtractReferenceIDs extracts reference IDs from string, []any, or []string.
func ExtractReferenceIDs(refValue any) []string {
	var refIDs []string
	switch v := refValue.(type) {
	case string:
		if v != emptyValue {
			refIDs = []string{v}
		}
	case []any:
		for _, item := range v {
			if str, ok := item.(string); ok && str != emptyValue {
				refIDs = append(refIDs, str)
			}
		}
	case []string:
		refIDs = v
	}
	return refIDs
}
