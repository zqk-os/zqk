package storage

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestChangeJournalEntry_StampsJobAndRunID(t *testing.T) {
	t.Setenv(zqkenv.JobID().Name(), "")
	t.Setenv(zqkenv.SchedulerJobID().Name(), "")
	t.Setenv(zqkenv.RunID().Name(), "")

	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Operational Dynamic Proof: context JobID and RunID are stamped onto journal instance.
	ctx := pkgctx.WithJobID(context.Background(), "SCH-autofix-run")
	ctx = pkgctx.WithRunID(ctx, "exec-autofix-001")
	now := time.Now().UTC()
	inst, ok := buildChangeJournalInstance(ctx, secCtx, "CHA-3676-1", now, &ChangeJournalEntryOptions{
		ChangeType:  OpUpdate,
		ObjectRef:   "backlog_item:BLI-1",
		DiffSummary: "status: planned -> error",
	})
	require.True(t, ok)
	assert.Equal(t, pkgctx.SystemAccountID, inst[objects.FieldKeyAccountID])
	assert.Equal(t, "SCH-autofix-run", inst[objects.FieldKeyJobID])
	assert.Equal(t, "exec-autofix-001", inst[objects.FieldKeyRunID])

	// 2. Environment fallback: ZQK_JOB_ID / ZQK_RUN_ID propagate when context has none.
	t.Setenv(zqkenv.JobID().Name(), "SCH-autofix-process-pending")
	t.Setenv(zqkenv.RunID().Name(), "exec-env-999")
	instEnv, ok := buildChangeJournalInstance(context.Background(), secCtx, "CHA-3676-2", now, &ChangeJournalEntryOptions{
		ChangeType:  OpUpdate,
		ObjectRef:   "backlog_item:BLI-2",
		DiffSummary: "status: planned -> completed",
	})
	require.True(t, ok)
	assert.Equal(t, "SCH-autofix-process-pending", instEnv[objects.FieldKeyJobID])
	assert.Equal(t, "exec-env-999", instEnv[objects.FieldKeyRunID])

	// 3. Explicit options override env/ctx; empty env/ctx omits job_id/run_id cleanly.
	instOverride, ok := buildChangeJournalInstance(context.Background(), secCtx, "CHA-3676-3", now, &ChangeJournalEntryOptions{
		ChangeType:  OpCreate,
		ObjectRef:   "goal:GOAL-1",
		DiffSummary: "created",
		JobID:       "SCH-explicit",
		RunID:       "run-explicit",
	})
	require.True(t, ok)
	assert.Equal(t, "SCH-explicit", instOverride[objects.FieldKeyJobID])
	assert.Equal(t, "run-explicit", instOverride[objects.FieldKeyRunID])

	t.Setenv(zqkenv.JobID().Name(), "")
	t.Setenv(zqkenv.RunID().Name(), "")
	instEmpty, ok := buildChangeJournalInstance(context.Background(), secCtx, "CHA-3676-4", now, &ChangeJournalEntryOptions{
		ChangeType:  OpCreate,
		ObjectRef:   "goal:GOAL-2",
		DiffSummary: "created",
	})
	require.True(t, ok)
	_, hasJob := instEmpty[objects.FieldKeyJobID]
	_, hasRun := instEmpty[objects.FieldKeyRunID]
	assert.False(t, hasJob)
	assert.False(t, hasRun)
}
