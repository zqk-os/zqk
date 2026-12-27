package storage

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
)

const (
	pr3582PlanID         = "PRI-PR3582-PLAN"
	pr3582ReadyChildID   = "BLI-PR3582-READY"
	pr3582StaleChildID   = "BLI-PR3582-STALE"
	pr3582UnreadableID   = "BLI-PR3582-UNREADABLE"
	pr3582RequirementID  = "REQ-PR3582-LINKED"
	pr3582OtherPlanID    = "PRI-PR3582-OTHER"
	pr3582ChildListLimit = 4
)

type pr3582StorageCtx = pkgctx.StorageContext

// pr3582PlanChildrenStorage lists every child as referencing the plan, but its reads say otherwise
// for the stale child and fail for the unreadable one, like a lagging reverse-reference index.
type pr3582PlanChildrenStorage struct {
	ObjectStorageProvider
	reads []string
}

func (f *pr3582PlanChildrenStorage) List(context.Context, *pkgctx.SecurityContext, *pr3582StorageCtx, ListFilter) (*QueryResult, error) {
	objs := make([]map[string]any, 0, pr3582ChildListLimit)
	for _, id := range []string{pr3582ReadyChildID, pr3582StaleChildID, pr3582UnreadableID, pr3582RequirementID} {
		objs = append(objs, map[string]any{objects.FieldKeyID: id, objects.FieldKeyPriorityPlanRef: pr3582PlanID})
	}
	return &QueryResult{Objects: objs}, nil
}

func (f *pr3582PlanChildrenStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	f.reads = append(f.reads, id)
	switch id {
	case pr3582UnreadableID:
		return nil, errfmt.Errorf("object %s is unreadable", id)
	case pr3582StaleChildID:
		return map[string]any{objects.FieldKeyID: id, objects.FieldKeyPriorityPlanRef: pr3582OtherPlanID, objects.FieldKeyStatus: objects.ObjectStatusConceptual}, nil
	default:
		return map[string]any{objects.FieldKeyID: id, objects.FieldKeyPriorityPlanRef: pr3582PlanID, objects.FieldKeyStatus: objects.ObjectStatusPlanned}, nil
	}
}

func pr3582CommitInTempRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=pr3582", "-c", "user.email=pr3582@example.invalid", "commit", "-q", "--allow-empty", "-m", "pr3582"},
	} {
		cmd := execwrap.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	cmd := execwrap.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = root
	out, err := cmd.Output()
	require.NoError(t, err)
	return root, strings.TrimSpace(string(out))
}

func TestKindProcessorContext_NilAndEmptyInputsAreInert(t *testing.T) {
	t.Parallel()
	var nilCtx *KindProcessorContext
	assert.Nil(t, nilCtx.Dependents(context.Background(), pr3582PlanID))
	obj, err := nilCtx.ReadObject(context.Background(), pr3582ReadyChildID)
	require.NoError(t, err)
	assert.Nil(t, obj)
	assert.Equal(t, objects.KindBacklogItem, nilCtx.InferKind(pr3582ReadyChildID), "a nil context falls back to the global ID validator")

	var nilRegistry *KindProcessorRegistry
	assert.Nil(t, nilRegistry.Get(objects.KindAgentTask))
	r := NewKindProcessorRegistry()
	r.Register(nil)
	assert.NotNil(t, r.Get(objects.KindAgentTask), "registering nil must not drop the default adapters")
}

func TestAgentTaskProcessor_OpenTaskStepBlocksWorkDone(t *testing.T) {
	t.Parallel()
	require.True(t, crud.AgentTaskWorkDoneRequiresCommit(objects.ObjectStatusImplemented))
	root, commit := pr3582CommitInTempRepo(t)
	kctx := &KindProcessorContext{ProjectRoot: root}
	task := map[string]any{
		objects.FieldKeyID:         "ATK-PR3582-STEPS",
		objects.FieldKeyStatus:     objects.ObjectStatusImplemented,
		objects.FieldKeyCommitHash: commit,
		objects.FieldKeyTaskSteps: []any{
			map[string]any{objects.FieldKeyStatus: "done"},
			map[string]any{objects.FieldKeyStatus: objects.ObjectStatusInProgress},
		},
	}

	err := (&AgentTaskProcessorAdapter{}).Process(context.Background(), kctx, task)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "task_step 2 is 'in_progress'")

	task[objects.FieldKeyTaskSteps] = []any{map[string]any{objects.FieldKeyStatus: "done"}, "not-a-step"}
	require.NoError(t, (&AgentTaskProcessorAdapter{}).Process(context.Background(), kctx, task), "closed steps and a real commit allow work-done")
}

func TestPriorityPlanProcessor_SkipsChildrenThatAreNotLinkedBacklogItems(t *testing.T) {
	t.Parallel()
	adapter := &PriorityPlanProcessorAdapter{}
	plan := map[string]any{objects.FieldKeyID: pr3582PlanID, objects.FieldKeyStatus: objects.ObjectStatusInProgress}
	require.NoError(t, adapter.Process(context.Background(), nil, plan), "without a processor context there is nothing to inspect")

	store := &pr3582PlanChildrenStorage{}
	kctx := &KindProcessorContext{Storage: store}
	require.NoError(t, adapter.Process(pkgctx.NewSystemContext(), kctx, plan))
	assert.ElementsMatch(t, []string{pr3582ReadyChildID, pr3582StaleChildID, pr3582UnreadableID}, store.reads,
		"only backlog items are read; the requirement is skipped by kind")

	plan[objects.FieldKeyStatus] = objects.ObjectStatusComplete
	err := adapter.Process(pkgctx.NewSystemContext(), kctx, plan)
	require.Error(t, err, "a planned child still blocks completion")
	assert.Contains(t, err.Error(), pr3582ReadyChildID)
	assert.NotContains(t, err.Error(), pr3582StaleChildID, "a child now linked to another plan must not block this one")
}
