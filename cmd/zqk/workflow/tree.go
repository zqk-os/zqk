package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// TreeNode represents a node in the dependency tree.
type TreeNode struct {
	ID       string      `json:"id" yaml:"id"`
	Type     string      `json:"type" yaml:"type"`
	Title    string      `json:"title" yaml:"title"`
	Status   string      `json:"status" yaml:"status"`
	Children []*TreeNode `json:"children,omitempty" yaml:"children,omitempty"`
}

// DependencyTreeResolver resolves and builds the dependency tree for a priority plan.
type DependencyTreeResolver struct {
	sp workflowStorage
}

// NewDependencyTreeResolver creates a new resolver instance.
func NewDependencyTreeResolver(sp workflowStorage) *DependencyTreeResolver {
	return &DependencyTreeResolver{sp: sp}
}

// NewTreeCmd returns workflow tree command.
func NewTreeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewValidateTreeCommandBuilder()
	cli.BindAsyncProgress(cmd, runTree)
	cli.RequireStorage(cmd, true)
	return cmd
}

func runTree(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		sp := proc.Storage()

		var flags clipkg.FlagBag
		priFlag := flags.String(cmd, "priority-plan")
		depth := flags.Int(cmd, "depth")
		_ = depth
		if err := flags.Err(); err != nil {
			return err
		}

		planID, err := resolvePriorityPlan(ctx, sp, strings.TrimSpace(priFlag))
		if err != nil {
			return err
		}

		resolver := NewDependencyTreeResolver(sp)
		rootNode, err := resolver.Resolve(ctx, planID)
		if err != nil {
			return err
		}

		// Handle format output
		format := proc.Format()
		if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
			return cli.FormatOutput(cmd, rootNode)
		}

		// Default friendly tree-text view
		var builder strings.Builder
		printTree(&builder, rootNode, "", true, 0, depth)
		return cli.WriteOutput(cmd, []byte(builder.String()))
	})(cmd, args)
}

type resolvedTreeData struct {
	planObj     map[string]any
	backlogObjs []map[string]any
	goalObjs    []map[string]any
	reqObjs     []map[string]any
	critObjs    []map[string]any
}

// Resolve fetches all related items and constructs the dependency tree.
func (r *DependencyTreeResolver) Resolve(ctx context.Context, planID string) (*TreeNode, error) {
	data, err := r.fetchTreeData(ctx, planID)
	if err != nil {
		return nil, err
	}

	goalMap := indexObjectsByID(data.goalObjs)
	critMap := indexObjectsByID(data.critObjs)

	planBacklogs := filterBacklogsByPlan(data.backlogObjs, planID)
	planGoalsSet := resolvePlanGoals(data.goalObjs, planBacklogs, planID)

	reqsByGoal := mapRequirementsToGoals(data.reqObjs)
	backlogsByReq := mapBacklogsToRequirements(planBacklogs)
	backlogsByGoal := mapBacklogsToGoals(planBacklogs)
	orphanBacklogs := findOrphanBacklogs(planBacklogs)
	criteriaByParent := mapCriteriaToParents(planBacklogs, data.reqObjs, critMap)

	rootNode := &TreeNode{
		ID:     planID,
		Type:   objects.KindPriorityPlan,
		Title:  objects.GetString(data.planObj, objects.FieldKeyTitle),
		Status: objects.GetString(data.planObj, objects.FieldKeyStatus),
	}

	for goalID := range planGoalsSet {
		goalObj, exists := goalMap[goalID]
		if !exists {
			continue
		}
		rootNode.Children = append(rootNode.Children, buildGoalTreeNode(goalID, goalObj, reqsByGoal, backlogsByReq, backlogsByGoal, criteriaByParent))
	}

	for _, bliObj := range orphanBacklogs {
		rootNode.Children = append(rootNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
	}

	return rootNode, nil
}

func (r *DependencyTreeResolver) fetchTreeData(ctx context.Context, planID string) (*resolvedTreeData, error) {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	planObj, err := r.sp.Read(ctx, secCtx, planID)
	if err != nil {
		return nil, errfmt.Errorf("failed to read priority plan %s: %w", planID, err)
	}

	backlogRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ForPlanNotArchived(objects.KindBacklogItem, planID).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, "requirement_ref", objects.FieldKeyRequirementRefs, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, errfmt.Errorf("failed to list backlog items: %w", err)
	}

	goalRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindGoal).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyRelatedObjectRefs, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPriorityPlanRefs).
		Build())
	if err != nil {
		return nil, errfmt.Errorf("failed to list goals: %w", err)
	}

	reqRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindRequirement).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, errfmt.Errorf("failed to list requirements: %w", err)
	}

	critRes, err := r.sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindCriteria).
		Fields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyBacklogItemRef, "requirement_ref", objects.FieldKeyRequirementRefs, "goal_ref", objects.FieldKeyGoalRefs).
		Build())
	if err != nil {
		return nil, errfmt.Errorf("failed to list criteria: %w", err)
	}

	return &resolvedTreeData{
		planObj:     planObj,
		backlogObjs: backlogRes.Objects,
		goalObjs:    goalRes.Objects,
		reqObjs:     reqRes.Objects,
		critObjs:    critRes.Objects,
	}, nil
}

func buildGoalTreeNode(
	goalID string,
	goalObj map[string]any,
	reqsByGoal map[string][]map[string]any,
	backlogsByReq map[string][]map[string]any,
	backlogsByGoal map[string][]map[string]any,
	criteriaByParent map[string][]map[string]any,
) *TreeNode {
	goalNode := &TreeNode{
		ID:     goalID,
		Type:   objects.KindGoal,
		Title:  objects.GetString(goalObj, objects.FieldKeyTitle),
		Status: objects.GetString(goalObj, objects.FieldKeyStatus),
	}

	for _, reqObj := range reqsByGoal[goalID] {
		reqID := objects.GetString(reqObj, objects.FieldKeyID)
		reqNode := &TreeNode{
			ID:     reqID,
			Type:   objects.KindRequirement,
			Title:  objects.GetString(reqObj, objects.FieldKeyTitle),
			Status: objects.GetString(reqObj, objects.FieldKeyStatus),
		}
		for _, bliObj := range backlogsByReq[reqID] {
			reqNode.Children = append(reqNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
		}
		reqNode.Children = append(reqNode.Children, buildCriteriaNodes(criteriaByParent[reqID])...)
		goalNode.Children = append(goalNode.Children, reqNode)
	}

	for _, bliObj := range backlogsByGoal[goalID] {
		goalNode.Children = append(goalNode.Children, buildBacklogTreeNode(bliObj, criteriaByParent))
	}

	return goalNode
}

func buildBacklogTreeNode(bliObj map[string]any, criteriaByParent map[string][]map[string]any) *TreeNode {
	bliID := objects.GetString(bliObj, objects.FieldKeyID)
	return &TreeNode{
		ID:       bliID,
		Type:     objects.KindBacklogItem,
		Title:    objects.GetString(bliObj, objects.FieldKeyTitle),
		Status:   objects.GetString(bliObj, objects.FieldKeyStatus),
		Children: buildCriteriaNodes(criteriaByParent[bliID]),
	}
}

func resolvePriorityPlan(ctx context.Context, sp workflowStorage, explicit string) (string, error) {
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

	// Try in_progress
	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ByStatus(objects.KindPriorityPlan, objects.ObjectStatusInProgress).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
		Limit(1).
		Build())
	if err == nil && len(res.Objects) > 0 {
		return objects.GetString(res.Objects[0], objects.FieldKeyID), nil
	}

	// Try active
	res, err = sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ByStatus(objects.KindPriorityPlan, objects.ObjectStatusActive).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
		Limit(1).
		Build())
	if err == nil && len(res.Objects) > 0 {
		return objects.GetString(res.Objects[0], objects.FieldKeyID), nil
	}

	// Try paused
	res, err = sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ByStatus(objects.KindPriorityPlan, objects.ObjectStatusPaused).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
		Limit(1).
		Build())
	if err == nil && len(res.Objects) > 0 {
		return objects.GetString(res.Objects[0], objects.FieldKeyID), nil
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

func filterBacklogsByPlan(objs []map[string]any, planID string) []map[string]any {
	var out []map[string]any
	for _, item := range objs {
		ref := objects.GetString(item, objects.FieldKeyPriorityPlanRef)
		refsRaw, hasRefs := item[objects.FieldKeyPriorityPlanRefs]
		inRefs := false
		if hasRefs {
			if refs, ok := refsRaw.([]any); ok {
				for _, r := range refs {
					if rStr, ok := r.(string); ok && rStr == planID {
						inRefs = true
						break
					}
				}
			}
		}
		if ref == planID || inRefs {
			out = append(out, item)
		}
	}
	return out
}

func resolvePlanGoals(goals []map[string]any, planBacklogs []map[string]any, planID string) map[string]bool {
	set := make(map[string]bool)
	for _, goal := range goals {
		ref := objects.GetString(goal, objects.FieldKeyPriorityPlanRef)
		refsRaw, hasRefs := goal[objects.FieldKeyPriorityPlanRefs]
		inRefs := false
		if hasRefs {
			if refs, ok := refsRaw.([]any); ok {
				for _, r := range refs {
					if rStr, ok := r.(string); ok && rStr == planID {
						inRefs = true
						break
					}
				}
			}
		}
		if !inRefs {
			if relsRaw, ok := goal[objects.FieldKeyRelatedObjectRefs]; ok && relsRaw != nil {
				if rels, ok := relsRaw.([]any); ok {
					for _, r := range rels {
						if rStr, ok := r.(string); ok && rStr == planID {
							inRefs = true
							break
						}
					}
				}
			}
		}
		if ref == planID || inRefs {
			set[objects.GetString(goal, objects.FieldKeyID)] = true
		}
	}
	for _, item := range planBacklogs {
		goalRefsRaw, ok := item[objects.FieldKeyGoalRefs]
		if ok {
			if goalRefs, ok := goalRefsRaw.([]any); ok {
				for _, g := range goalRefs {
					if gStr, ok := g.(string); ok && gStr != "" {
						set[gStr] = true
					}
				}
			}
		}
	}
	return set
}

func mapRequirementsToGoals(reqs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, req := range reqs {
		goalRefsRaw, ok := req[objects.FieldKeyGoalRefs]
		if ok {
			if goalRefs, ok := goalRefsRaw.([]any); ok {
				for _, g := range goalRefs {
					if gStr, ok := g.(string); ok {
						m[gStr] = append(m[gStr], req)
					}
				}
			}
		}
	}
	return m
}

func mapBacklogsToRequirements(backlogs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, item := range backlogs {
		reqRefsRaw, ok := item[objects.FieldKeyRequirementRefs]
		if ok {
			if reqRefs, ok := reqRefsRaw.([]any); ok {
				for _, r := range reqRefs {
					if rStr, ok := r.(string); ok {
						m[rStr] = append(m[rStr], item)
					}
				}
			}
		}
	}
	return m
}

func mapBacklogsToGoals(backlogs []map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, item := range backlogs {
		reqRefsRaw, okR := item[objects.FieldKeyRequirementRefs]
		hasReq := okR && reqRefsRaw != nil && len(reqRefsRaw.([]any)) > 0
		if !hasReq {
			goalRefsRaw, ok := item[objects.FieldKeyGoalRefs]
			if ok {
				if goalRefs, ok := goalRefsRaw.([]any); ok {
					for _, g := range goalRefs {
						if gStr, ok := g.(string); ok {
							m[gStr] = append(m[gStr], item)
						}
					}
				}
			}
		}
	}
	return m
}

func findOrphanBacklogs(backlogs []map[string]any) []map[string]any {
	var out []map[string]any
	for _, item := range backlogs {
		goalRefsRaw, okG := item[objects.FieldKeyGoalRefs]
		reqRefsRaw, okR := item[objects.FieldKeyRequirementRefs]
		hasGoal := okG && goalRefsRaw != nil && len(goalRefsRaw.([]any)) > 0
		hasReq := okR && reqRefsRaw != nil && len(reqRefsRaw.([]any)) > 0
		if !hasGoal && !hasReq {
			out = append(out, item)
		}
	}
	return out
}

func mapCriteriaToParents(backlogs []map[string]any, reqs []map[string]any, critMap map[string]map[string]any) map[string][]map[string]any {
	m := make(map[string][]map[string]any)
	for _, item := range backlogs {
		id := objects.GetString(item, objects.FieldKeyID)
		critRefsRaw, ok := item[objects.FieldKeyCriteriaRefs]
		if ok {
			if critRefs, ok := critRefsRaw.([]any); ok {
				for _, c := range critRefs {
					if cStr, ok := c.(string); ok {
						if critObj, exists := critMap[cStr]; exists {
							m[id] = append(m[id], critObj)
						}
					}
				}
			}
		}
	}
	for _, req := range reqs {
		id := objects.GetString(req, objects.FieldKeyID)
		critRefsRaw, ok := req[objects.FieldKeyCriteriaRefs]
		if ok {
			if critRefs, ok := critRefsRaw.([]any); ok {
				for _, c := range critRefs {
					if cStr, ok := c.(string); ok {
						if critObj, exists := critMap[cStr]; exists {
							m[id] = append(m[id], critObj)
						}
					}
				}
			}
		}
	}
	return m
}

func buildCriteriaNodes(critObjs []map[string]any) []*TreeNode {
	var out []*TreeNode
	for _, obj := range critObjs {
		out = append(out, &TreeNode{
			ID:     objects.GetString(obj, objects.FieldKeyID),
			Type:   objects.KindCriteria,
			Title:  objects.GetString(obj, objects.FieldKeyTitle),
			Status: objects.GetString(obj, objects.FieldKeyStatus),
		})
	}
	return out
}

func printTree(b *strings.Builder, node *TreeNode, prefix string, isLast bool, currentDepth int, maxDepth int) {
	if currentDepth > maxDepth {
		totalDeps := countTotalDescendants(node)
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
		printTree(b, child, newPrefix, i == numChildren-1, currentDepth+1, maxDepth)
	}
}

func countTotalDescendants(node *TreeNode) int {
	count := len(node.Children)
	for _, child := range node.Children {
		count += countTotalDescendants(child)
	}
	return count
}
