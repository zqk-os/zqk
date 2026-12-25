package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// TreeStorage provides read and list operations required by DependencyTreeResolver.
type TreeStorage interface {
	Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// TreeNode represents a node in the dependency tree.
type TreeNode struct {
	ID       string      `json:"id" yaml:"id"`
	Type     string      `json:"type" yaml:"type"`
	Title    string      `json:"title" yaml:"title"`
	Status   string      `json:"status" yaml:"status"`
	Children []*TreeNode `json:"children,omitempty" yaml:"children,omitempty"`
}

// TreeEntities holds pre-fetched kernel objects used to assemble a dependency tree.
type TreeEntities struct {
	Backlogs []map[string]any
	Goals    []map[string]any
	Reqs     []map[string]any
	Crits    []map[string]any
}

// DependencyTreeResolver resolves and builds the dependency tree for a priority plan.
type DependencyTreeResolver struct {
	sp TreeStorage
}

// NewDependencyTreeResolver creates a new resolver instance.
func NewDependencyTreeResolver(sp TreeStorage) *DependencyTreeResolver {
	return &DependencyTreeResolver{sp: sp}
}

// Resolve fetches all related items and constructs the dependency tree.
func (r *DependencyTreeResolver) Resolve(ctx context.Context, planID string) (*TreeNode, error) {
	planObj, entities, err := r.fetchTreeEntities(ctx, planID)
	if err != nil {
		return nil, err
	}
	return AssembleTree(planID, planObj, entities), nil
}

func (r *DependencyTreeResolver) fetchTreeEntities(ctx context.Context, planID string) (map[string]any, *TreeEntities, error) {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	planObj, err := r.sp.Read(ctx, secCtx, planID)
	if err != nil {
		return nil, nil, errfmt.Errorf("failed to read priority plan %s: %w", planID, err)
	}
	if planObj == nil {
		return nil, nil, errfmt.Errorf("priority plan %s not found", planID)
	}

	backlogRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ForPlanNotArchived(objects.KindBacklogItem, planID).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, "requirement_ref", objects.FieldKeyRequirementRefs, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, nil, errfmt.Errorf("failed to list backlog items: %w", err)
	}

	goalRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindGoal).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyRelatedObjectRefs, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPriorityPlanRefs).
		Build())
	if err != nil {
		return nil, nil, errfmt.Errorf("failed to list goals: %w", err)
	}

	reqRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindRequirement).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, nil, errfmt.Errorf("failed to list requirements: %w", err)
	}

	critRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindCriteria).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyBacklogItemRef, "requirement_ref", objects.FieldKeyRequirementRefs, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, nil, errfmt.Errorf("failed to list criteria: %w", err)
	}

	return planObj, &TreeEntities{
		Backlogs: backlogRes.Objects,
		Goals:    goalRes.Objects,
		Reqs:     reqRes.Objects,
		Crits:    critRes.Objects,
	}, nil
}

// AssembleTree constructs a deterministic dependency tree rooted at planID.
func AssembleTree(planID string, planObj map[string]any, entities *TreeEntities) *TreeNode {
	goalMap := indexObjectsByID(entities.Goals)
	critMap := indexObjectsByID(entities.Crits)

	planBacklogs := FilterBacklogsByPlan(entities.Backlogs, planID)
	planGoalsSet := ResolvePlanGoals(entities.Goals, planBacklogs, planID)

	reqsByGoal := mapRequirementsToGoals(entities.Reqs)
	backlogsByReq := mapBacklogsToRequirements(planBacklogs)
	backlogsByGoal := MapBacklogsToGoals(planBacklogs)
	orphanBacklogs := findOrphanBacklogs(planBacklogs)
	criteriaByParent := mapCriteriaToParents(planBacklogs, entities.Reqs, critMap)

	rootNode := newTreeNode(planID, objects.KindPriorityPlan, planObj)

	goalIDs := make([]string, 0, len(planGoalsSet))
	for goalID := range planGoalsSet {
		goalIDs = append(goalIDs, goalID)
	}
	slices.Sort(goalIDs)
	for _, goalID := range goalIDs {
		goalObj, exists := goalMap[goalID]
		if !exists {
			continue
		}
		goalNode := buildGoalTreeNode(goalID, goalObj, reqsByGoal[goalID], backlogsByReq, backlogsByGoal[goalID], criteriaByParent)
		rootNode.Children = append(rootNode.Children, goalNode)
	}

	for _, bliObj := range orphanBacklogs {
		rootNode.Children = append(rootNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
	}

	return rootNode
}

func newTreeNode(id, kind string, obj map[string]any) *TreeNode {
	return &TreeNode{
		ID:     id,
		Type:   kind,
		Title:  objects.GetString(obj, objects.FieldKeyTitle),
		Status: objects.GetString(obj, objects.FieldKeyStatus),
	}
}

func buildBacklogTreeNode(bliObj map[string]any, criteriaByParent map[string][]map[string]any) *TreeNode {
	bliID := objects.GetString(bliObj, objects.FieldKeyID)
	bliNode := newTreeNode(bliID, objects.KindBacklogItem, bliObj)
	bliNode.Children = buildCriteriaNodes(criteriaByParent[bliID])
	return bliNode
}

func buildGoalTreeNode(
	goalID string,
	goalObj map[string]any,
	reqs []map[string]any,
	backlogsByReq map[string][]map[string]any,
	directBacklogs []map[string]any,
	criteriaByParent map[string][]map[string]any,
) *TreeNode {
	goalNode := newTreeNode(goalID, objects.KindGoal, goalObj)

	for _, reqObj := range reqs {
		reqID := objects.GetString(reqObj, objects.FieldKeyID)
		reqNode := newTreeNode(reqID, objects.KindRequirement, reqObj)
		for _, bliObj := range backlogsByReq[reqID] {
			reqNode.Children = append(reqNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
		}
		reqNode.Children = append(reqNode.Children, buildCriteriaNodes(criteriaByParent[reqID])...)
		goalNode.Children = append(goalNode.Children, reqNode)
	}

	for _, bliObj := range directBacklogs {
		goalNode.Children = append(goalNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
	}

	return goalNode
}

// ResolvePriorityPlan resolves an explicit priority plan ID or selects the active/in_progress/paused plan.
func ResolvePriorityPlan(ctx context.Context, sp TreeStorage, explicit string) (string, error) {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	if explicit != "" {
		obj, err := sp.Read(ctx, secCtx, explicit)
		if err == nil && obj != nil {
			return explicit, nil
		}
		res, lerr := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			ById(objects.KindPriorityPlan, explicit).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
			Limit(1).
			Build())
		if lerr == nil && len(res.Objects) > 0 {
			return objects.GetString(res.Objects[0], objects.FieldKeyID), nil
		}
		return "", errfmt.Errorf("explicit priority plan %s not found", explicit)
	}

	for _, status := range []string{objects.ObjectStatusInProgress, objects.ObjectStatusActive, objects.ObjectStatusPaused} {
		res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			ByStatus(objects.KindPriorityPlan, status).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
			Limit(1).
			Build())
		if err == nil && len(res.Objects) > 0 {
			return objects.GetString(res.Objects[0], objects.FieldKeyID), nil
		}
	}

	return "", errfmt.Errorf("no active, in_progress, or paused priority plan found; please specify one with --priority-plan")
}

func indexObjectsByID(objs []map[string]any) map[string]map[string]any {
	m := make(map[string]map[string]any)
	for _, obj := range objs {
		m[objects.GetString(obj, objects.FieldKeyID)] = obj
	}
	return m
}

func hasPlanRef(obj map[string]any, planID string) bool {
	if objects.GetString(obj, objects.FieldKeyPriorityPlanRef) == planID {
		return true
	}
	return slices.Contains(ToStringSlice(obj[objects.FieldKeyPriorityPlanRefs]), planID)
}

// FilterBacklogsByPlan filters backlog items belonging to planID.
func FilterBacklogsByPlan(objs []map[string]any, planID string) []map[string]any {
	var out []map[string]any
	for _, item := range objs {
		if hasPlanRef(item, planID) {
			out = append(out, item)
		}
	}
	return out
}

// ToStringSlice normalizes string, []string, or []any field values into a string slice.
func ToStringSlice(val any) []string {
	if val == nil {
		return nil
	}
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		res := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				res = append(res, s)
			}
		}
		return res
	case string:
		if v != "" {
			return []string{v}
		}
	}
	return nil
}

// ResolvePlanGoals collects goal IDs referenced directly by planID or via planBacklogs.
func ResolvePlanGoals(goals []map[string]any, planBacklogs []map[string]any, planID string) map[string]bool {
	set := make(map[string]bool)
	for _, goal := range goals {
		if hasPlanRef(goal, planID) || slices.Contains(ToStringSlice(goal[objects.FieldKeyRelatedObjectRefs]), planID) {
			set[objects.GetString(goal, objects.FieldKeyID)] = true
		}
	}
	for _, item := range planBacklogs {
		for _, gStr := range ToStringSlice(item[objects.FieldKeyGoalRefs]) {
			if gStr != "" {
				set[gStr] = true
			}
		}
	}
	return set
}

func mapRequirementsToGoals(reqs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, req := range reqs {
		for _, gStr := range ToStringSlice(req[objects.FieldKeyGoalRefs]) {
			if gStr != "" {
				m[gStr] = append(m[gStr], req)
			}
		}
	}
	return m
}

func mapBacklogsToRequirements(backlogs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, item := range backlogs {
		for _, rStr := range ToStringSlice(item[objects.FieldKeyRequirementRefs]) {
			if rStr != "" {
				m[rStr] = append(m[rStr], item)
			}
		}
	}
	return m
}

// MapBacklogsToGoals groups backlog items that have no requirement refs by their goal refs.
func MapBacklogsToGoals(backlogs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, item := range backlogs {
		if len(ToStringSlice(item[objects.FieldKeyRequirementRefs])) == 0 {
			for _, gStr := range ToStringSlice(item[objects.FieldKeyGoalRefs]) {
				if gStr != "" {
					m[gStr] = append(m[gStr], item)
				}
			}
		}
	}
	return m
}

func findOrphanBacklogs(backlogs []map[string]any) []map[string]any {
	var out []map[string]any
	for _, item := range backlogs {
		goalRefs := ToStringSlice(item[objects.FieldKeyGoalRefs])
		reqRefs := ToStringSlice(item[objects.FieldKeyRequirementRefs])
		if len(goalRefs) == 0 && len(reqRefs) == 0 {
			out = append(out, item)
		}
	}
	return out
}

func mapCriteriaToParents(backlogs []map[string]any, reqs []map[string]any, critMap map[string]map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	appendCriteria := func(objs []map[string]any) {
		for _, obj := range objs {
			id := objects.GetString(obj, objects.FieldKeyID)
			for _, cStr := range ToStringSlice(obj[objects.FieldKeyCriteriaRefs]) {
				if critObj, exists := critMap[cStr]; exists {
					m[id] = append(m[id], critObj)
				}
			}
		}
	}
	appendCriteria(backlogs)
	appendCriteria(reqs)
	return m
}

func buildCriteriaNodes(critObjs []map[string]any) []*TreeNode {
	var out []*TreeNode
	for _, obj := range critObjs {
		out = append(out, newTreeNode(objects.GetString(obj, objects.FieldKeyID), objects.KindCriteria, obj))
	}
	return out
}

// PrintTree renders a dependency tree up to maxDepth into b.
func PrintTree(b *strings.Builder, node *TreeNode, prefix string, isLast bool, currentDepth int, maxDepth int) {
	if currentDepth > maxDepth {
		totalDeps := CountTotalDescendants(node)
		if totalDeps > 0 {
			connector := "└── "
			if !isLast {
				connector = "├── "
			}
			fmt.Fprintf(b, "%s%s... (+%d rolled up dependencies)\n", prefix, connector, totalDeps)
		}
		return
	}

	connector := "├── "
	if isLast {
		connector = "└── "
	}

	if prefix == "" {
		fmt.Fprintf(b, "%s [%s] %s\n", node.ID, node.Status, node.Title)
	} else {
		fmt.Fprintf(b, "%s%s%s [%s] %s\n", prefix, connector, node.ID, node.Status, node.Title)
	}

	newPrefix := prefix
	if currentDepth > 0 {
		if isLast {
			newPrefix += "    "
		} else {
			newPrefix += "│   "
		}
	}

	numChildren := len(node.Children)
	for i, child := range node.Children {
		PrintTree(b, child, newPrefix, i == numChildren-1, currentDepth+1, maxDepth)
	}
}

// CountTotalDescendants returns the total number of descendant nodes under node.
func CountTotalDescendants(node *TreeNode) int {
	count := len(node.Children)
	for _, child := range node.Children {
		count += CountTotalDescendants(child)
	}
	return count
}
