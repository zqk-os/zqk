package object

import (
	"bytes"
	stdctx "context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func seedPromoteTimeoutGoal(t *testing.T, provider storage.ObjectStorageProvider, ctx stdctx.Context, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Timeout Final State Goal " + id,
		objects.FieldKeyDescription:   "Goal fixture for verifying batch and multi-hop promote timeout final state reporting.",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusOriginated)
}

func buildPromoteTestCmdWithContext(t *testing.T, ctx stdctx.Context, projectRoot string, provider storage.ObjectStorageProvider, buf *bytes.Buffer, args ...string) (*cobra.Command, *cli.Processor) {
	t.Helper()
	rootCmd := &cobra.Command{Use: "zqk"}
	if rootCmd.PersistentFlags().Lookup("format") == nil {
		rootCmd.PersistentFlags().String("format", "table", "Output format")
	}
	objectCmd := NewObjectCmd()
	rootCmd.AddCommand(objectCmd)
	promoteCmd := NewPromoteCmd()
	promoteCmd.SetOut(buf)
	promoteCmd.SetErr(buf)
	rootCmd.SetOut(buf)
	rootCmd.SetErr(buf)

	ctx = cli.WithStorageProvider(ctx, provider)
	ctx = pkgctx.WithCommandOutputWriter(ctx, buf)
	promoteCmd.SetContext(ctx)
	rootCmd.SetContext(ctx)

	setTestCLIContext(t, promoteCmd, projectRoot, provider)
	if len(args) > 0 {
		require.NoError(t, promoteCmd.Flags().Parse(args))
	}

	proc, err := cli.NewProcessor(promoteCmd)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := proc.Close(); closeErr != nil {
			t.Errorf("proc.Close: %v", closeErr)
		}
	})
	return promoteCmd, proc
}

func TestExecuteLifecycleTransitions_TimeoutReportsReadbackFinalState_Batch(t *testing.T) {
	tempDir, provider, sysCtx, secCtx := setupPromoteArgGuardTestEnv(t)

	goal1 := "GOAL-TMOUT-BATCH-1"
	goal2 := "GOAL-TMOUT-BATCH-2"
	goal3 := "GOAL-TMOUT-BATCH-3"
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goal1)
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goal2)
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goal3)

	baseCtx, cancel := stdctx.WithCancelCause(sysCtx)
	t.Cleanup(func() { cancel(nil) })

	var buf bytes.Buffer
	promoteCmd, proc := buildPromoteTestCmdWithContext(t, baseCtx, tempDir, provider, &buf)

	err := executeLifecycleTransitionsWithTarget(
		promoteCmd,
		proc,
		[]string{goal1, goal2, goal3},
		"promote",
		"promotion",
		objects.ObjectStatusProposed,
		func(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
			// Promote GOAL-1 cleanly, then expire the context before GOAL-2 runs.
			err := promoteTarget(cmd, proc, tc, target)
			if target.id == goal1 {
				cancel(stdctx.DeadlineExceeded)
			}
			return err
		},
	)
	require.Error(t, err)
	msg := err.Error()

	assert.Contains(t, msg, goal2+": skipped due to context timeout (current status: originated, target: proposed)")
	assert.Contains(t, msg, goal3+": skipped due to context timeout (current status: originated, target: proposed)")
	assert.Contains(t, msg, "final object states:")
	assert.Contains(t, msg, goal1+": proposed (reached target)")
	assert.Contains(t, msg, goal2+": originated (target: proposed)")
	assert.Contains(t, msg, goal3+": originated (target: proposed)")

	// Verify persisted storage matches reported final states.
	assertPersistedGoalStatus(t, provider, sysCtx, secCtx, goal1, objects.ObjectStatusProposed)
	assertPersistedGoalStatus(t, provider, sysCtx, secCtx, goal2, objects.ObjectStatusOriginated)
}

func assertPersistedGoalStatus(t *testing.T, provider storage.ObjectStorageProvider, ctx stdctx.Context, secCtx *pkgctx.SecurityContext, id, want string) {
	t.Helper()
	obj, err := provider.Read(ctx, secCtx, id)
	require.NoError(t, err)
	assert.Equal(t, want, objects.GetString(obj, objects.FieldKeyStatus))
}

func TestPromoteMultiHop_TimeoutReportsAlreadyTransitionedIntermediateStatus(t *testing.T) {
	tempDir, provider, sysCtx, secCtx := setupPromoteArgGuardTestEnv(t)

	goalID := "GOAL-TMOUT-MULTIHOP-1"
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goalID)

	// Hop 0 succeeds without timeout: originated -> proposed.
	out0, err0 := executeObjectCommand(t, tempDir, provider, "promote", goalID)
	require.NoError(t, err0, "initial promote hop failed: %s", out0)

	// Simulate hop 1 encountering an already-expired deadline during `promote <id> --to active`.
	expiredCtx, cancel := stdctx.WithCancelCause(sysCtx)
	cancel(stdctx.DeadlineExceeded)

	var buf bytes.Buffer
	promoteCmd, proc := buildPromoteTestCmdWithContext(t, expiredCtx, tempDir, provider, &buf, "--to", objects.ObjectStatusActive)

	err := promoteObjectIDs(promoteCmd, proc, []string{goalID})
	require.Error(t, err)
	msg := err.Error()

	// Caller must be told the object is already at `proposed` (not left guessing whether it stayed `originated`).
	assert.Contains(t, msg, "current status: proposed, target: active")
	assert.Contains(t, msg, "final object states:")
	assert.Contains(t, msg, goalID+": proposed (target: active)")
}

func TestExecuteLifecycleTransitions_MidHandlerTimeoutReportsReadbackAndRemaining(t *testing.T) {
	tempDir, provider, sysCtx, secCtx := setupPromoteArgGuardTestEnv(t)

	goal1 := "GOAL-TMOUT-MID-1"
	goal2 := "GOAL-TMOUT-MID-2"
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goal1)
	seedPromoteTimeoutGoal(t, provider, sysCtx, secCtx, goal2)

	var buf bytes.Buffer
	promoteCmd, proc := buildPromoteTestCmdWithContext(t, sysCtx, tempDir, provider, &buf)

	err := executeLifecycleTransitionsWithTarget(
		promoteCmd,
		proc,
		[]string{goal1, goal2},
		"promote",
		"promotion",
		"",
		func(cmd *cobra.Command, proc *cli.Processor, tc *transitionContext, target *loadedLifecycleTarget) error {
			// Simulate handler succeeding on disk, then returning DeadlineExceeded before returning nil.
			if err := promoteTarget(cmd, proc, tc, target); err != nil {
				return err
			}
			return stdctx.DeadlineExceeded
		},
	)
	require.Error(t, err)
	msg := err.Error()

	assert.Contains(t, msg, goal1+" (current status: proposed)")
	assert.Contains(t, msg, goal2+": skipped due to context timeout (current status: originated)")
	assert.Contains(t, msg, "final object states:")
	assert.Contains(t, msg, goal1+": proposed")
	assert.Contains(t, msg, goal2+": originated")
}

func TestPromoteTimeoutState_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "object", "transition_helpers.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_timeout_state_gh3005_test.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, "AuditFile(%s)", f)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
