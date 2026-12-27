package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestCov85FetchOrchestratePriorityPlanItems_ListError(t *testing.T) {
	t.Parallel()
	state := &orchestratorState{sp: &cov85OrchStorage{listErr: errCov85Orch}, secCtx: cov85Sec(), planID: "PRI-COV85"}
	out, err := orchestrateStageFetchBacklogItems(&pipeline.Context{Ctx: context.Background()}, state)
	require.ErrorIs(t, err, errCov85Orch)
	assert.Contains(t, err.Error(), "failed to load backlog items for plan: PRI-COV85")
	assert.Nil(t, out)
}

func TestCov85FetchOrchestratePipelineTasks(t *testing.T) {
	t.Parallel()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"PIP-COV85": cov85Obj("PIP-COV85", objects.KindPipeline, "active", map[string]any{
			objects.FieldKeyAgentTaskRefs: []any{"ATK-COV85-1", 7, "ATK-COV85-GONE", "ATK-COV85-2"},
		}),
		"PIP-NOREFS":  cov85Obj("PIP-NOREFS", objects.KindPipeline, "active", nil),
		"ATK-COV85-1": cov85Obj("ATK-COV85-1", objects.KindAgentTask, "approved", nil),
		"ATK-COV85-2": cov85Obj("ATK-COV85-2", objects.KindAgentTask, "approved", nil),
	}}
	ctx := context.Background()

	state := &orchestratorState{sp: sp, secCtx: cov85Sec(), planID: "PIP-COV85", isPipeline: true}
	out, err := orchestrateStageFetchBacklogItems(&pipeline.Context{Ctx: ctx}, state)
	require.NoError(t, err)
	require.Same(t, state, out)
	require.Len(t, state.items, 2)
	assert.Equal(t, "ATK-COV85-1", state.items[0][objects.FieldKeyID])
	assert.Equal(t, "ATK-COV85-2", state.items[1][objects.FieldKeyID])

	assert.Nil(t, fetchOrchestratePipelineTasks(ctx, &orchestratorState{sp: sp, secCtx: cov85Sec(), planID: "PIP-NOREFS"}))
	assert.Nil(t, fetchOrchestratePipelineTasks(ctx, &orchestratorState{sp: sp, secCtx: cov85Sec(), planID: "PIP-MISSING"}))
}

func TestCov85BuildOrchestrateStrategicItems_DefaultPersona(t *testing.T) {
	t.Parallel()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"STR-COV85": cov85Obj("STR-COV85", objects.KindStrategicPlan, "active", map[string]any{objects.FieldKeyPersonaRefs: []any{"", 3}}),
	}}
	items := buildOrchestrateStrategicItems(context.Background(), &orchestratorState{sp: sp, secCtx: cov85Sec(), planID: "STR-COV85", title: "Cov"})
	require.Len(t, items, 5)
	for _, item := range items {
		assert.Equal(t, []string{objects.ConstPersonaDefaultAgent}, item[objects.FieldKeyPersonaRefs])
	}
	assert.Equal(t, "STRAT-REV-STR-COV85-CEO", items[0][objects.FieldKeyID])
	assert.Equal(t, "hater-persona", items[4]["sub_agent"])
}

func TestCov85OrchestrationFailureLogging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{}}
	recordOrchestrationExecutorFailure(ctx, &orchestratorState{sp: sp, secCtx: cov85Sec()}, "ATK-COV85-MISSING", errCov85Orch)
	assert.Empty(t, sp.objs, "a missing task must not be recreated by failure persistence")

	appendOrchestrateFeedEvent(ctx, agentfeed.AppendEventInput{ProjectRoot: t.TempDir(), Message: "   "})

	logFile, err := os.Create(filepath.Join(t.TempDir(), "ATK-COV85.log"))
	require.NoError(t, err)
	require.NoError(t, logFile.Close())
	closeOrchestrationLogFile(ctx, "ATK-COV85", logFile)
	assert.ErrorIs(t, logFile.Close(), os.ErrClosed)
}

func newCov85ProcState(t *testing.T, sp *cov85OrchStorage, items []map[string]any) (*orchestratorState, *bytes.Buffer) {
	t.Helper()
	root, _, secCtx := newBoundaryAgentEnv(t)
	proc := newBoundaryAgentProc(t, root)
	var out bytes.Buffer
	cmd := NewOrchestrateCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	return &orchestratorState{cmd: cmd, proc: proc, sp: sp, secCtx: secCtx, items: items}, &out
}

func TestCov85OrchestrateStageGateShockwave(t *testing.T) {
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"BLI-UP-DONE": cov85Obj("BLI-UP-DONE", objects.KindBacklogItem, objects.ObjectStatusComplete, map[string]any{
			objects.FieldKeyTitle: "Upstream done", objects.FieldKeyArtifacts: []any{"pkg/up.go"},
		}),
		"BLI-UP-OPEN": cov85Obj("BLI-UP-OPEN", objects.KindBacklogItem, "in_progress", nil),
	}}
	ready := map[string]any{objects.FieldKeyID: "BLI-READY", "depends_on": []any{"BLI-UP-DONE"}}
	free := map[string]any{objects.FieldKeyID: "BLI-FREE"}
	blocked := map[string]any{objects.FieldKeyID: "BLI-BLOCKED", "depends_on": []any{"BLI-UP-OPEN"}}
	state, out := newCov85ProcState(t, sp, []map[string]any{ready, blocked, free})

	got, err := orchestrateStageGateShockwave(&pipeline.Context{Ctx: context.Background()}, state)
	require.NoError(t, err)
	require.Same(t, state, got)
	require.Len(t, state.items, 2)
	assert.Equal(t, "BLI-READY", state.items[0][objects.FieldKeyID])
	assert.Contains(t, state.items[0]["upstream_deliverables_section"], "Deliverable Artifact: `pkg/up.go`")
	assert.NotContains(t, state.items[1], "upstream_deliverables_section")
	assert.Contains(t, out.String(), "withheld 1 dependent task(s)")
}

func TestCov85OrchestrateStageFilterPersona_ExcludesAll(t *testing.T) {
	items := []map[string]any{
		{objects.FieldKeyID: "BLI-A", objects.FieldKeyPersonaRefs: []any{"PER-OTHER"}},
		{objects.FieldKeyID: "BLI-B", objects.FieldKeyAssigneePersonaRef: "PER-OTHER"},
	}
	state, out := newCov85ProcState(t, &cov85OrchStorage{objs: map[string]map[string]any{}}, items)
	state.opts.PersonaID = "PER-COV85"

	got, err := orchestrateStageFilterPersona(&pipeline.Context{Ctx: context.Background()}, state)
	require.NoError(t, err)
	require.Same(t, state, got)
	assert.Empty(t, state.items)
	assert.Equal(t, "coder-agent", state.personaRole)
	assert.Contains(t, out.String(), "Persona filter PER-COV85 excluded all 2 item(s)")
}
