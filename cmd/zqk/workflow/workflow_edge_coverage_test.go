package workflow

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWorkflowEdgeCoverage_GenerateTracePipelineBundleAndVDSHelpers(t *testing.T) {
	// Exported GenerateTracePipelineBundle wrapper (previously 0.0%).
	reqObj := map[string]any{
		objects.FieldKeyID:    "REQ-EDGE-001",
		objects.FieldKeyKind:  objects.KindRequirement,
		objects.FieldKeyTitle: "Edge coverage requirement",
	}
	bundle, ids, ok := GenerateTracePipelineBundle("REQ-EDGE-001", reqObj, nil, 3)
	require.NotNil(t, bundle)
	assert.True(t, ok)
	assert.NotEmpty(t, ids)

	// persistVDSReport writes last_evaluate.json and fails closed when state path is a file.
	t.Run("persistVDSReport_success_and_error", func(t *testing.T) {
		tmpDir := t.TempDir()
		rep := &vds.Report{}
		require.NoError(t, persistVDSReport(tmpDir, rep))

		lastPath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StateDir, "vds", "last_evaluate.json")
		data, err := fileutil.ReadFile(lastPath)
		require.NoError(t, err)
		assert.NotEmpty(t, data)

		blockedRoot := filepath.Join(tmpDir, "blocked")
		require.NoError(t, fileutil.WriteFile(blockedRoot, []byte("file"), paths.FilePerm644))
		err = persistVDSReport(blockedRoot, rep)
		assert.Error(t, err)
	})

	// vdsTitleLookup returns nil when proc has nil storage.
	assert.Nil(t, vdsTitleLookup(&cli.Processor{}))
}

func TestWorkflowEdgeCoverage_WhatsNextSyncSweepAndHelpers(t *testing.T) {
	// Case 1: Full runWhatsNextSyncSweep with active priority plan, in_progress BLI,
	// active convergence_session, and active agent_task with task_steps.
	t.Run("sync_sweep_with_active_task_steps_and_session", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

		cmd := NewWhatsNextCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		outPath := filepath.Join(proj.Root, "whats_next_out.json")
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, cmd.Flags().Set("output", outPath))
		initTestCmdContext(t, cmd, proj.Root, nil)

		proc, err := cli.NewProcessor(cmd)
		require.NoError(t, err)
		sp := proc.Storage()
		sec := pkgctx.NewSystemSecurityContext()
		ctx := pkgctx.NewSystemContext()

		seedObjs := []map[string]any{
			{
				objects.FieldKeyID:     "PRI-SWEEP-001",
				objects.FieldKeyKind:   objects.KindPriorityPlan,
				objects.FieldKeyTitle:  "Sweep Active Plan",
				objects.FieldKeyStatus: objects.ObjectStatusInProgress,
			},
			{
				objects.FieldKeyID:              "BLI-SWEEP-001",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyTitle:           "Active BLI",
				objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
				objects.FieldKeyPriorityPlanRef: "PRI-SWEEP-001",
			},
			{
				objects.FieldKeyID:     "CVS-SWEEP-001",
				objects.FieldKeyKind:   objects.KindConvergenceSession,
				objects.FieldKeyTitle:  "Active Session",
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			{
				objects.FieldKeyID:                 "ATK-SWEEP-001",
				objects.FieldKeyKind:               objects.KindAgentTask,
				objects.FieldKeyTitle:              "Execute Sweep Task",
				objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
				objects.FieldKeyAssigneePersonaRef: objects.DefaultSystemAccountID,
				objects.FieldKeyPipelineRef:        "PRI-SWEEP-001",
				objects.FieldKeyDescription:        "Work on active BLI",
				objects.FieldKeyTaskSteps: []any{
					map[string]any{
						objects.FieldKeyTitle:       "Run tests",
						objects.FieldKeyStatus:      "pending",
						objects.FieldKeyDescription: "Execute unit tests",
						objects.FieldKeyCommand:     "go test ./...",
					},
				},
			},
		}
		for _, obj := range seedObjs {
			_ = sp.Create(ctx, sec, obj)
		}

		err = runWhatsNextSyncSweep(cmd, nil, proc, proj.Root, "PRI-SWEEP-001", "", "", "peer-edge", true)
		require.NoError(t, err)
		written, err := fileutil.ReadFile(outPath)
		require.NoError(t, err)
		assert.Contains(t, string(written), "zqk_whats_next_v1")
	})

	// Case 2: Helper edge branches (countLinkedBLIs, countOpenLinkedBLIs, summarizePriorityPlan,
	// priorityPlanLooksShaped, formatWhatsNextLLMSpendLine singular/plural/error/blank-window).
	t.Run("helper_edge_branches", func(t *testing.T) {
		ctx := context.Background()
		sp := &mockWhatsNextStorage{data: map[string]map[string]any{
			"BLI-1": {
				objects.FieldKeyID:              "BLI-1",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
				objects.FieldKeyPriorityPlanRef: "PRI-H-1",
			},
		}}
		assert.Equal(t, 1, countLinkedBLIs(ctx, sp, "PRI-H-1"))
		assert.Equal(t, 1, countOpenLinkedBLIs(ctx, sp, "PRI-H-1", nil))

		id, sum := summarizePriorityPlan(nil)
		assert.Empty(t, id)
		assert.Nil(t, sum)
		assert.False(t, priorityPlanLooksShaped(nil))
		_ = priorityPlanLooksShaped(map[string]any{
			objects.FieldKeyDescription: "Shaped plan description",
			"workstream_ref":            "WS-1",
		})

		assert.Equal(t, "", formatWhatsNextLLMSpendLine(nil))
		lineSingular := formatWhatsNextLLMSpendLine(&whatsnext.LLMSpendSummary{
			Window:       "",
			TotalCostUSD: 0.1234,
			Runs:         1,
			ErrorRuns:    1,
			TotalTokens:  500,
			TopModel:     "gpt-5",
		})
		assert.Contains(t, lineSingular, "24h")
		assert.Contains(t, lineSingular, "1 run (1 error)")
		assert.Contains(t, lineSingular, "top model: gpt-5")

		linePlural := formatWhatsNextLLMSpendLine(&whatsnext.LLMSpendSummary{
			Window:       "7d",
			TotalCostUSD: 1.5,
			Runs:         3,
			ErrorRuns:    2,
			TotalTokens:  12000,
		})
		assert.Contains(t, linePlural, "3 runs (2 errors)")

		tmpDir := t.TempDir()
		out := whatsNextOut{}
		applyLLMSpendSummary(&out, tmpDir)
	})
}
