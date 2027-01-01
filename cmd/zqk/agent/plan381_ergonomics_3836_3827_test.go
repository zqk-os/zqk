package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOrchestrate_Issue3836_BatchPlanNoExecuteIsTrueDryRun(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "batch_noexec_3836",
		SeedSchemaPlane: true,
	})
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:     "PER-BATCH-DRY-1",
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyName:   "Dry Run Engineer",
		objects.FieldKeyTitle:  "Dry Run Engineer",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}, objects.ObjectStatusApproved)
	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:     "REQ-BATCH-DRY-1",
		objects.FieldKeyKind:   objects.KindRequirement,
		objects.FieldKeyTitle:  "Dry Run Req",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:       "CRI-BATCH-DRY-1",
		objects.FieldKeyKind:     objects.KindCriteria,
		objects.FieldKeyTitle:    "Dry Run Crit",
		objects.FieldKeyCategory: "functional",
		objects.FieldKeyStatus:   "awaiting_verification",
	}, "awaiting_verification")
	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:            "PRI-BATCH-DRY-3836",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Batch Dry Run Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPersonaRefs:   []any{"PER-BATCH-DRY-1"},
	}, objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:              "BLI-BATCH-DRY-1",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Item 1",
		objects.FieldKeyDescription:     "Implement dry run check",
		objects.FieldKeyRequirementRefs: []any{"REQ-BATCH-DRY-1"},
		objects.FieldKeyCriteriaRefs:    []any{"CRI-BATCH-DRY-1"},
		objects.FieldKeyEstimatedEffort: "1d",
		objects.FieldKeyPersonaRef:      "PER-BATCH-DRY-1",
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: "PRI-BATCH-DRY-3836",
		objects.FieldKeySchemaVersion:   "2.0.0",
	}, objects.ObjectStatusPlanned)

	out, err := executeAgentCommand(t, proj.Root, proj.FileStorage, "orchestrate", "PRI-BATCH-DRY-3836", "--batch-plan", "--no-execute", "--format", "json")
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload), "raw output: %s", out)
	assert.Equal(t, false, payload["envelopes_minted"])
	assert.Equal(t, false, payload["worktrees_created"])
	assert.Equal(t, "batch_plan_emitted", payload["delivery_result"])
}

func TestPrepareContext_Issue3836_CompactAndNoKernelWrite(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "prep_compact_3836",
		SeedSchemaPlane: true,
	})
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	skillDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SkillsSubdir, "big-skill")
	require.NoError(t, fileutil.MkdirAll(skillDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# Big Skill\nUNIQUE_SKILL_BODY_MARKER_3836\n"), paths.FilePerm644))

	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:          "ASK-BIG-3836",
		objects.FieldKeyKind:        objects.KindAgentSkill,
		objects.FieldKeyName:        "big-skill",
		objects.FieldKeyTitle:       "Big Skill",
		objects.FieldKeyDescription: "Big skill summary",
		objects.FieldKeyStatus:      objects.ObjectStatusApproved,
		objects.FieldKeyFilePath:    filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, "big-skill", "SKILL.md"),
	}))
	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "PER-COMPACT-3836",
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyName:   "Compact Engineer",
		objects.FieldKeyTitle:  "Compact Engineer",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
		"skill_refs":           []string{"ASK-BIG-3836"},
		"work_class":           string(agentprompt.WorkClassCoding),
	}))

	out, err := executeAgentCommand(t, proj.Root, proj.FileStorage,
		"prepare-context",
		"--persona-ref", "PER-COMPACT-3836",
		"--description", "Implement feature in clone",
		"--compact",
		"--no-kernel-write",
		"--format", "agent-prompt",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, "UNIQUE_SKILL_BODY_MARKER_3836")
	assert.NotContains(t, out, "Mandatory Execution Steps (Mutation Evidence Required)")
	assert.Contains(t, out, "no_kernel_writes")
}

func TestAgentSeatBindAndWhoami_Issue3827(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "seat_bind_3827",
		SeedSchemaPlane: true,
	})
	t.Setenv("ZQK_AGENT_ID", "")
	t.Setenv("ZQK_SEAT_ID", "")

	// Bind terminal 1 to seat-alpha with shared host session_id.
	t.Setenv("ZQK_SEAT_TOKEN", "tok-alpha")
	_, err := executeAgentCommand(t, proj.Root, proj.FileStorage, "seat", "bind", "--agent-id", "seat-alpha", "--persona-ref", "PER-A", "--session-id", "shared-host-sess")
	require.NoError(t, err)

	// Bind terminal 2 to seat-beta with the SAME host session_id.
	t.Setenv("ZQK_SEAT_TOKEN", "tok-beta")
	_, err = executeAgentCommand(t, proj.Root, proj.FileStorage, "seat", "bind", "--agent-id", "seat-beta", "--persona-ref", "PER-B", "--session-id", "shared-host-sess")
	require.NoError(t, err)

	// Verify whoami in terminal 1 resolves seat-alpha.
	t.Setenv("ZQK_SEAT_TOKEN", "tok-alpha")
	outA, err := executeAgentCommand(t, proj.Root, proj.FileStorage, "seat", "whoami", "--session-id", "shared-host-sess", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, outA, `"agent_id": "seat-alpha"`)

	// Register wait on seat-beta; continuation hook in terminal 2 must honor seat-beta's wait.
	t.Setenv("ZQK_SEAT_TOKEN", "tok-beta")
	now := time.Now().UTC()
	_, err = agentfeed.RegisterWait(proj.Root, agentfeed.WaitInput{
		SeatID:        "seat-beta",
		ConditionKind: agentfeed.WaitConditionPerson,
		ClearedBy:     "human",
		ExpiresAt:     now.Add(time.Hour),
		Now:           now,
	})
	require.NoError(t, err)

	var out bytes.Buffer
	err = runContinuationHookWithOptions(
		context.Background(),
		pkgctx.NewSystemSecurityContext(),
		proj.FileStorage,
		continuationHookOptions{
			ProjectRoot: proj.Root,
			Vendor:      "claude_code",
			RawOutput:   true,
			Now:         func() time.Time { return now.Add(time.Minute) },
		},
		bytes.NewBufferString(`{"session_id":"shared-host-sess","stop_hook_active":false}`),
		&out,
	)
	require.NoError(t, err)
	assert.Empty(t, out.String(), "seat-beta wait must allow stop even with shared host session_id")
}
