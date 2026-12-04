package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSelectActiveCoordinatorSessionID(t *testing.T) {
	t.Run("empty returns empty", func(t *testing.T) {
		assert.Equal(t, "", selectActiveCoordinatorSessionID(nil))
		assert.Equal(t, "", selectActiveCoordinatorSessionID([]map[string]any{}))
	})

	t.Run("ignores non-active statuses", func(t *testing.T) {
		sessions := []map[string]any{
			{objects.FieldKeyID: "CVS-DONE", objects.FieldKeyStatus: "completed"},
			{objects.FieldKeyID: "CVS-PAUSED", objects.FieldKeyStatus: "paused"},
			{objects.FieldKeyID: "CVS-DRAFT", objects.FieldKeyStatus: "draft"},
			{objects.FieldKeyID: "CVS-ABANDONED", objects.FieldKeyStatus: "abandoned"},
		}
		assert.Equal(t, "", selectActiveCoordinatorSessionID(sessions))
	})

	t.Run("accepts active and in_progress", func(t *testing.T) {
		assert.Equal(t, "CVS-ACT-001", selectActiveCoordinatorSessionID([]map[string]any{
			{objects.FieldKeyID: "CVS-ACT-001", objects.FieldKeyStatus: "active"},
		}))
		assert.Equal(t, "CVS-INP-001", selectActiveCoordinatorSessionID([]map[string]any{
			{objects.FieldKeyID: "CVS-INP-001", objects.FieldKeyStatus: "in_progress"},
		}))
	})

	t.Run("prefers coordinator role over child refs over plain active", func(t *testing.T) {
		sessions := []map[string]any{
			{objects.FieldKeyID: "CVS-001-PLAIN", objects.FieldKeyStatus: "active"},
			{
				objects.FieldKeyID:                "CVS-002-PARENT",
				objects.FieldKeyStatus:            "active",
				objects.FieldKeyRelatedObjectRefs: []string{"CVS-CHILD-001"},
			},
			{
				objects.FieldKeyID:     "CVS-003-ROLE",
				objects.FieldKeyStatus: "in_progress",
				"role":                 "coordinator",
			},
		}
		assert.Equal(t, "CVS-003-ROLE", selectActiveCoordinatorSessionID(sessions))

		// Without explicit coordinator role, prefers session with child CVS refs.
		assert.Equal(t, "CVS-002-PARENT", selectActiveCoordinatorSessionID(sessions[:2]))
	})
}

func runConvergenceSubcommandForTest(t *testing.T, projectRoot string, args []string) (string, error) {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	t.Setenv(zqkenv.TestRoot().Name(), projectRoot)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "1")

	cmd := NewSchedulerConvergenceCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)

	cliCtx := cli.ContextForProjectRoot(projectRoot)
	cli.SetContext(cmd, cliCtx)
	for _, sub := range cmd.Commands() {
		cli.SetContext(sub, cliCtx)
		sub.SetOut(&buf)
		sub.SetErr(&buf)
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))

	err := cmd.Execute()
	return buf.String(), err
}

func TestConvergenceRecordOverseerRun_NoActiveSessionSkipsCleanly(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})

	out, err := runConvergenceSubcommandForTest(t, proj.Root, []string{"record-overseer-run"})
	require.NoError(t, err)
	assert.Contains(t, out, "skipped: no active coordinator session")

	jsonOut, err := runConvergenceSubcommandForTest(t, proj.Root, []string{"record-overseer-run", "--format", "json"})
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.Equal(t, "skipped", payload["status"])
	assert.Equal(t, "no active coordinator session", payload["reason"])
	assert.Equal(t, "skipped: no active coordinator session", payload["message"])
}

func TestConvergenceRecordOverseerRun_AutoResolvesActiveSession(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	opCtx := context.Background()
	sec := pkgctx.NewTestSecurityContext()

	require.NoError(t, proj.FileStorage.Create(opCtx, sec, map[string]any{
		objects.FieldKeyID:               "CVS-DONE-001",
		objects.FieldKeyKind:             objects.KindConvergenceSession,
		objects.FieldKeyStatus:           "completed",
		objects.FieldKeyCurrentPhase:     "c6_exit",
		objects.FieldKeyOutcomeCharacter: "expected",
		objects.FieldKeyHypothesis:       "Done hypothesis",
		objects.FieldKeyDesiredEndState:  "Done end state",
		objects.FieldKeyTitle:            "Completed Session",
	}))
	require.NoError(t, proj.FileStorage.Create(opCtx, sec, map[string]any{
		objects.FieldKeyID:               "CVS-ACTIVE-COORD",
		objects.FieldKeyKind:             objects.KindConvergenceSession,
		objects.FieldKeyStatus:           "active",
		objects.FieldKeyCurrentPhase:     "c2_triage",
		objects.FieldKeyOutcomeCharacter: "expected",
		objects.FieldKeyHypothesis:       "Active hypothesis",
		objects.FieldKeyDesiredEndState:  "Active end state",
		objects.FieldKeyTitle:            "Active Coordinator Session",
	}))

	jsonOut, err := runConvergenceSubcommandForTest(t, proj.Root, []string{
		"record-overseer-run", "--format", "json", "--skip-rollup-gates",
	})
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.Equal(t, "CVS-ACTIVE-COORD", payload["coordinator_session_id"])
}

func TestConvergenceRecordOverseerRun_ExplicitCoordinatorPreserved(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	opCtx := context.Background()
	sec := pkgctx.NewTestSecurityContext()

	for _, id := range []string{"CVS-COORD-A", "CVS-COORD-B"} {
		require.NoError(t, proj.FileStorage.Create(opCtx, sec, map[string]any{
			objects.FieldKeyID:               id,
			objects.FieldKeyKind:             objects.KindConvergenceSession,
			objects.FieldKeyStatus:           "active",
			objects.FieldKeyCurrentPhase:     "c1_scope",
			objects.FieldKeyOutcomeCharacter: "expected",
			objects.FieldKeyHypothesis:       "Hypothesis for " + id,
			objects.FieldKeyDesiredEndState:  "Desired state for " + id,
			objects.FieldKeyTitle:            "Session " + id,
		}))
	}

	// Explicit --coordinator-session-id flag
	jsonOut, err := runConvergenceSubcommandForTest(t, proj.Root, []string{
		"record-overseer-run", "--coordinator-session-id", "CVS-COORD-B", "--format", "json", "--skip-rollup-gates",
	})
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.Equal(t, "CVS-COORD-B", payload["coordinator_session_id"])

	// Positional coordinator session id argument
	posOut, err := runConvergenceSubcommandForTest(t, proj.Root, []string{
		"record-overseer-run", "CVS-COORD-B", "--format", "json", "--skip-rollup-gates",
	})
	require.NoError(t, err)
	var posPayload map[string]any
	require.NoError(t, json.Unmarshal([]byte(posOut), &posPayload))
	assert.Equal(t, "CVS-COORD-B", posPayload["coordinator_session_id"])

	// Explicit nonexistent session still returns an error
	_, err = runConvergenceSubcommandForTest(t, proj.Root, []string{
		"record-overseer-run", "--coordinator-session-id", "CVS-DOES-NOT-EXIST", "--skip-rollup-gates",
	})
	require.Error(t, err)
}
