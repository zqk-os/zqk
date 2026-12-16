package object

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func setupPromoteArgGuardTestEnv(t *testing.T) (string, *storage.FileObjectStorage, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	tempDir, provider := setupRequirementsTestStorage(t)
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	return tempDir, provider, ctx, secCtx
}

func TestParseTargetObjectIDs_PositionalStatusAndNonIDGuards(t *testing.T) {
	t.Parallel()

	t.Run("rejects_status_keywords_after_id", func(t *testing.T) {
		t.Parallel()
		statuses := []string{
			"complete", "COMPLETE", "completed", "active", "planned",
			"in_progress", "archived", "draft", "originated", "testing",
		}
		for _, st := range statuses {
			cmd := NewPromoteCmd()
			_, err := parseTargetObjectIDs(cmd, []string{"BLI-101", st})
			require.Error(t, err, "expected positional status %q to be rejected", st)
			assert.Contains(t, err.Error(), "--to "+strings.ToLower(st))
			assert.Contains(t, err.Error(), "BLI-101")
			assert.Contains(t, err.Error(), "promote")
		}
	})

	t.Run("rejects_status_in_comma_list_and_ids_flag", func(t *testing.T) {
		t.Parallel()
		cmdComma := NewPromoteCmd()
		_, err := parseTargetObjectIDs(cmdComma, []string{"BLI-101,complete"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--to complete")

		cmdIDs := NewPromoteCmd()
		require.NoError(t, cmdIDs.Flags().Set("ids", "BLI-101,complete"))
		_, err = parseTargetObjectIDs(cmdIDs, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--to complete")
	})

	t.Run("rejects_status_before_id_or_standalone", func(t *testing.T) {
		t.Parallel()
		cmd := NewPromoteCmd()
		_, err := parseTargetObjectIDs(cmd, []string{"complete", "BLI-101"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--to complete")
		assert.Contains(t, err.Error(), "BLI-101")

		_, err = parseTargetObjectIDs(cmd, []string{"complete"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--to complete")
	})

	t.Run("rejects_non_id_token_after_object_id", func(t *testing.T) {
		t.Parallel()
		cmd := NewPromoteCmd()
		_, err := parseTargetObjectIDs(cmd, []string{"BLI-101", "compelte"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--to")
		assert.Contains(t, err.Error(), "BLI-101")
	})

	t.Run("rejects_status_keyword_for_demote", func(t *testing.T) {
		t.Parallel()
		cmd := NewDemoteCmd()
		_, err := parseTargetObjectIDs(cmd, []string{"REQ-101", "active"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "demote")
		assert.Contains(t, err.Error(), "--to active")
		assert.Contains(t, err.Error(), "REQ-101")
	})

	t.Run("allows_multi_id_and_single_semantic_title", func(t *testing.T) {
		t.Parallel()
		cmdMulti := NewPromoteCmd()
		got, err := parseTargetObjectIDs(cmdMulti, []string{"BLI-1", "REQ-2", "CRI-3"})
		require.NoError(t, err)
		assert.Equal(t, []string{"BLI-1", "REQ-2", "CRI-3"}, got)

		cmdComma := NewPromoteCmd()
		got, err = parseTargetObjectIDs(cmdComma, []string{"BLI-1,REQ-2", "CRI-3"})
		require.NoError(t, err)
		assert.Equal(t, []string{"BLI-1", "REQ-2", "CRI-3"}, got)

		cmdIDs := NewPromoteCmd()
		require.NoError(t, cmdIDs.Flags().Set("ids", "REQ-2,CRI-3"))
		got, err = parseTargetObjectIDs(cmdIDs, []string{"BLI-1"})
		require.NoError(t, err)
		assert.Equal(t, []string{"BLI-1", "REQ-2", "CRI-3"}, got)

		var nilCmd *cobra.Command
		got, err = parseTargetObjectIDs(nilCmd, []string{"Phase 16 Architecture"})
		require.NoError(t, err)
		assert.Equal(t, []string{"Phase 16 Architecture"}, got)
	})
}

func TestObjectPromote_RejectsStrayStatusKeywordWithoutMutatingUnrelatedObject(t *testing.T) {
	tempDir, provider, ctx, secCtx := setupPromoteArgGuardTestEnv(t)

	parentGoalID := "GOAL-GUARD-PARENT"
	targetReqID := "REQ-GUARD-TARGET"
	unrelatedCompleteGoalID := "GOAL-GUARD-UNRELATED-COMPLETE"
	unrelatedProposedGoalID := "GOAL-GUARD-UNRELATED-PROPOSED"

	seedObjs := []struct {
		obj    map[string]any
		status string
	}{
		{
			obj: map[string]any{
				objects.FieldKeyID:            parentGoalID,
				objects.FieldKeyKind:          objects.KindGoal,
				objects.FieldKeyTitle:         "Parent Active Goal",
				objects.FieldKeyDescription:   "Parent goal anchoring guard regression requirement.",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyTarget:        "100",
				objects.FieldKeyMetric:        "percent",
			},
			status: objects.ObjectStatusActive,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            targetReqID,
				objects.FieldKeyKind:          objects.KindRequirement,
				objects.FieldKeyTitle:         "Guard Target Requirement",
				objects.FieldKeyDescription:   "Requirement that operator tries to promote without --to.",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyGoalRefs:      []any{parentGoalID},
			},
			status: objects.ObjectStatusActive,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            unrelatedCompleteGoalID,
				objects.FieldKeyKind:          objects.KindGoal,
				objects.FieldKeyTitle:         "Audit complete pipeline",
				objects.FieldKeyDescription:   "Unrelated goal whose title contains 'complete' for fuzzy-match regression proof.",
				objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyTarget:        "100",
				objects.FieldKeyMetric:        "percent",
			},
			status: objects.ObjectStatusOriginated,
		},
		{
			obj: map[string]any{
				objects.FieldKeyID:            unrelatedProposedGoalID,
				objects.FieldKeyKind:          objects.KindGoal,
				objects.FieldKeyTitle:         "Proposed backup architecture",
				objects.FieldKeyDescription:   "Unrelated goal whose title contains 'proposed' for demote fuzzy-match regression proof.",
				objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyTarget:        "100",
				objects.FieldKeyMetric:        "percent",
			},
			status: objects.ObjectStatusOriginated,
		},
	}
	for _, item := range seedObjs {
		storage.CreateCASVisible(t, provider, ctx, secCtx, item.obj, item.status)
	}

	// 1. `zqk object promote <id> complete` must fail closed and leave unrelated objects untouched.
	out, err := executeObjectCommand(t, tempDir, provider, "promote", targetReqID, "complete")
	require.Error(t, err, "promote with positional status keyword must fail; output=%s", out)
	assert.Contains(t, err.Error(), "--to complete")

	reqObj, readErr := provider.Read(ctx, secCtx, targetReqID)
	require.NoError(t, readErr)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(reqObj, objects.FieldKeyStatus))

	unrelatedObj, readErr := provider.Read(ctx, secCtx, unrelatedCompleteGoalID)
	require.NoError(t, readErr)
	assert.Equal(t, objects.ObjectStatusOriginated, objects.GetString(unrelatedObj, objects.FieldKeyStatus),
		"unrelated goal %s must not be fuzzy-resolved or mutated by positional 'complete'", unrelatedCompleteGoalID)

	// 2. Dry-run must also reject stray positional status keywords before resolution.
	dryOut, dryErr := executeObjectCommand(t, tempDir, provider, "promote", targetReqID, "complete", "--dry-run")
	require.Error(t, dryErr, "promote --dry-run with positional status keyword must fail; output=%s", dryOut)
	assert.Contains(t, dryErr.Error(), "--to complete")

	// 3. `zqk object demote <id> proposed` must fail closed and leave unrelated objects untouched.
	demoteOut, demoteErr := executeObjectCommand(t, tempDir, provider, "demote", targetReqID, "proposed")
	require.Error(t, demoteErr, "demote with positional status keyword must fail; output=%s", demoteOut)
	assert.Contains(t, demoteErr.Error(), "--to proposed")
	assert.Contains(t, demoteErr.Error(), "demote")

	unrelatedPropObj, readErr := provider.Read(ctx, secCtx, unrelatedProposedGoalID)
	require.NoError(t, readErr)
	assert.Equal(t, objects.ObjectStatusOriginated, objects.GetString(unrelatedPropObj, objects.FieldKeyStatus),
		"unrelated goal %s must not be fuzzy-resolved or mutated by positional 'proposed'", unrelatedProposedGoalID)
}

func TestObjectPromote_ExplicitToCompleteAndMultiIDPositional(t *testing.T) {
	tempDir, provider, ctx, secCtx := setupPromoteArgGuardTestEnv(t)

	goalID := "GOAL-GUARD-TO-001"
	critID := "CRIT-GUARD-TO-001"
	reqID := "REQ-GUARD-TO-001"
	tstID := "TST-GUARD-TO-001"
	seedGH2996RequirementFixture(t, provider, goalID, critID, reqID, tstID)

	breakGlassCtx := pkgctx.WithLifecycleBreakGlass(ctx, "seed verified criteria and test case for explicit --to complete test")
	require.NoError(t, provider.Update(breakGlassCtx, secCtx, critID, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusValidated,
	}))
	require.NoError(t, provider.Update(breakGlassCtx, secCtx, tstID, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}))

	// 1. Explicit `--to complete` succeeds cleanly across intermediate hops.
	out, err := executeObjectCommand(t, tempDir, provider, "promote", reqID, "--to", objects.ObjectStatusComplete)
	require.NoError(t, err, "promote --to complete failed: %s", out)

	reqObj, err := provider.Read(ctx, secCtx, reqID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusComplete, objects.GetString(reqObj, objects.FieldKeyStatus))

	// 2. Multi-ID positional promotion `promote <id1> <id2>` promotes both objects cleanly.
	goal1 := "GOAL-MULTI-001"
	goal2 := "GOAL-MULTI-002"
	for _, gid := range []string{goal1, goal2} {
		storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
			objects.FieldKeyID:            gid,
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Multi-ID Promote Goal " + gid,
			objects.FieldKeyDescription:   "Goal verifying multi-ID positional promote continues working.",
			objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyTarget:        "100",
			objects.FieldKeyMetric:        "percent",
		}, objects.ObjectStatusOriginated)
	}

	multiOut, multiErr := executeObjectCommand(t, tempDir, provider, "promote", goal1, goal2)
	require.NoError(t, multiErr, "multi-ID positional promote failed: %s", multiOut)

	for _, gid := range []string{goal1, goal2} {
		obj, readErr := provider.Read(ctx, secCtx, gid)
		require.NoError(t, readErr)
		assert.Equal(t, objects.ObjectStatusProposed, objects.GetString(obj, objects.FieldKeyStatus),
			"expected %s to advance to proposed", gid)
	}
}

func TestPromoteArgGuard_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "object", "transition_helpers.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_arg_guard_test.go"),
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
