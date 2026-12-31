package agent

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
)

// TestOrchestrateDispatchParallel_SerialisesStatusWrites dispatches several items
// through the worker pool into a shared bytes.Buffer, the writer the MCP in-process
// runner installs. Under -race it fails if workers write status lines unsynchronised.
func TestOrchestrateDispatchParallel_SerialisesStatusWrites(t *testing.T) {
	// Without a default budget the pool falls back to one worker and dispatch is serial.
	prevBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 64}))
	t.Cleanup(func() { goroutinelabels.SetDefaultBudget(prevBudget) })

	root, provider, secCtx, proc, ctx := newBoundaryAgentProcEnv(t)
	commitGH3509Repo(t, root, writeGH3509RepoFiles(t, root, false))

	var out bytes.Buffer
	cmd := NewOrchestrateCmd()
	ctx = pkgctx.WithCommandOutputWriter(ctx, &out)
	cmd.SetContext(ctx)
	state := &orchestratorState{
		cmd: cmd, proc: proc, sp: provider, secCtx: secCtx,
		planID: "PRI-ORCH-RACE", title: "Orchestrate race plan",
		opts:      OrchestrateOptions{SessionID: "SES-ORCH-RACE"},
		testCases: &orchestrationTestCaseIndex{},
	}
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID: "PRI-ORCH-RACE", objects.FieldKeyKind: objects.KindPriorityPlan,
		objects.FieldKeyTitle: "Orchestrate race plan", objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		objects.FieldKeyDescription:   "Priority plan for orchestrate dispatch race test",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID: gh3509PersonaID, objects.FieldKeyKind: objects.KindPersona,
		objects.FieldKeyTitle: "Race Engineer", objects.FieldKeyName: "Race Engineer",
		objects.FieldKeyRole: "software_engineer", objects.FieldKeyStatus: objects.ObjectStatusApproved,
		objects.FieldKeyDescription: "Engineer persona for the orchestrate race regression",
	}))
	const itemCount = 4
	for i := range itemCount {
		item := map[string]any{
			objects.FieldKeyID: fmt.Sprintf("BLI-ORCH-RACE-%d", i), objects.FieldKeyKind: objects.KindBacklogItem,
			objects.FieldKeyTitle:              fmt.Sprintf("Orchestrate race item %d", i),
			objects.FieldKeyDescription:        "Implement the add helper in app.py",
			objects.FieldKeyStatus:             objects.ObjectStatusPlanned,
			objects.FieldKeyAssigneePersonaRef: gh3509PersonaID,
		}
		require.NoError(t, provider.Create(ctx, secCtx, item))
		state.items = append(state.items, item)
	}

	_, err := runOrchestrateDispatchParallel(&pipeline.Context{Ctx: ctx}, state, time.Minute)
	require.NoError(t, err)

	text := out.String()
	require.Equal(t, itemCount, strings.Count(text, "No validation configured"), "output=%s", text)
	require.Equal(t, itemCount, strings.Count(text, "Prepared native executor task"), "output=%s", text)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(line, "   - ") {
			continue
		}
		require.Truef(t, strings.HasPrefix(line, "ℹ️  No validation configured") || strings.HasPrefix(line, "🚀 Prepared native executor task"),
			"status lines must not interleave: %q", line)
	}
}
