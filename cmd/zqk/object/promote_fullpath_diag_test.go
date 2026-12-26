package object

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	testPromoteCmdName               = "promote"
	testPromoteFlagTo                = "--to"
	testPromoteFlagDryRun            = "--dry-run"
	testPromoteFlagFormat            = "--format"
	testPromoteFormatJSON            = "json"
	testPromoteStatusTesting         = "testing"
	testPromoteTDDRedPhaseToken      = "tdd red phase"
	testPromoteCriteriaCategory      = "acceptance"
	testPromoteAdditionalPathHeading = "Additional unmet conditions along path"
	testPromoteRejectedHeading       = "Rejected candidates (nearest first):"
	testPromoteTipPrefix             = "Tip:"
)

func buildLinearPromoteTestLifecycle() *objects.Lifecycle {
	return &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: objects.ObjectStatusOriginated},
			{Value: objects.ObjectStatusExploring},
			{Value: objects.ObjectStatusDeferred},
			{Value: objects.ObjectStatusPlanned},
			{Value: testPromoteStatusTesting},
			{Value: objects.ObjectStatusInProgress},
			{Value: objects.ObjectStatusComplete, Terminal: true, WorkDone: true},
			{Value: objects.ObjectStatusArchived, Terminal: true, Archive: true},
		},
		Transitions: []objects.Transition{
			{From: objects.ObjectStatusOriginated, To: objects.ObjectStatusExploring, Manual: true},
			{From: objects.ObjectStatusOriginated, To: objects.ObjectStatusDeferred, Manual: true},
			{From: objects.ObjectStatusDeferred, To: objects.ObjectStatusInProgress, Manual: true},
			{From: objects.ObjectStatusExploring, To: objects.ObjectStatusPlanned, Manual: true},
			{From: objects.ObjectStatusPlanned, To: testPromoteStatusTesting, Manual: true},
			{From: testPromoteStatusTesting, To: objects.ObjectStatusInProgress, Manual: true},
			{From: objects.ObjectStatusInProgress, To: objects.ObjectStatusComplete, Manual: true},
			{From: objects.ObjectStatusComplete, To: objects.ObjectStatusArchived, Manual: true},
		},
		PercentComplete: objects.PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				objects.ObjectStatusOriginated: 1,
				objects.ObjectStatusDeferred:   2,
				objects.ObjectStatusExploring:  5,
				objects.ObjectStatusPlanned:    15,
				testPromoteStatusTesting:       25,
				objects.ObjectStatusInProgress: 50,
				objects.ObjectStatusComplete:   100,
				objects.ObjectStatusArchived:   100,
			},
		},
	}
}

func promoteFullPathTestContexts() (context.Context, *pkgctx.SecurityContext) {
	return storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext()
}

func seedDraftBlockedPromoteBLI(t *testing.T, provider storage.ObjectStorageProvider, criID, bliID string) {
	t.Helper()
	ctx, secCtx := promoteFullPathTestContexts()
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            criID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Draft Criterion Blocking Promote Hop 1",
		objects.FieldKeyDescription:   "Unpromoted draft criterion used to block hop 1 via cross-plane membrane validation.",
		objects.FieldKeyCategory:      testPromoteCriteriaCategory,
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Promote Full-Path Diagnostic Test BLI",
		objects.FieldKeyDescription:   "Backlog item referencing an unpromoted draft criterion to trigger multi-hop lookahead.",
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCriteriaRefs:  []string{criID},
	}))
}

func readPromoteFullPathStatus(t *testing.T, provider storage.ObjectStorageProvider, id string) string {
	t.Helper()
	ctx, secCtx := promoteFullPathTestContexts()
	obj, err := provider.Read(ctx, secCtx, id)
	require.NoError(t, err)
	return objects.GetString(obj, objects.FieldKeyStatus)
}

func TestPromoteFullPathDiag_StaticFloor_BFSAndFormatting(t *testing.T) {
	t.Parallel()

	lc := buildLinearPromoteTestLifecycle()

	path := shortestForwardPromotePath(lc, objects.ObjectStatusOriginated, objects.ObjectStatusInProgress, promoteDryRunMaxHops)
	require.Equal(t, []string{
		objects.ObjectStatusOriginated,
		objects.ObjectStatusExploring,
		objects.ObjectStatusPlanned,
		testPromoteStatusTesting,
		objects.ObjectStatusInProgress,
	}, path, "BFS must find shortest forward path while excluding non-progress deferred shortcut")

	archivePath := shortestForwardPromotePath(lc, objects.ObjectStatusInProgress, objects.ObjectStatusArchived, promoteDryRunMaxHops)
	require.Equal(t, []string{
		objects.ObjectStatusInProgress,
		objects.ObjectStatusComplete,
		objects.ObjectStatusArchived,
	}, archivePath, "explicit archived target must allow terminal-to-archived hop")

	msg := formatStuckPromote("BLI-FULLPATH-001", promoteStuckDiag{
		Kind:                objects.KindBacklogItem,
		CurrentStatus:       objects.ObjectStatusOriginated,
		CurrentPercent:      1,
		UsedTransitionGraph: true,
		GraphNeighbors:      []string{objects.ObjectStatusExploring},
		ProbeOrder:          []string{objects.ObjectStatusExploring},
		TargetStatus:        objects.ObjectStatusInProgress,
		TargetPath:          path,
		RemainingPathFailures: []promotePathHopFailure{
			{From: objects.ObjectStatusExploring, Status: objects.ObjectStatusPlanned, Reason: "priority_plan_ref: required"},
			{From: testPromoteStatusTesting, Status: objects.ObjectStatusInProgress, Reason: "criteria_refs: active test_case_refs required"},
		},
	}, []string{objects.ObjectStatusExploring}, map[string]string{
		objects.ObjectStatusExploring: "description [required]: required field missing",
	})

	assert.Contains(t, msg, testPromoteRejectedHeading)
	assert.Contains(t, msg, "Additional unmet conditions along path to 'in_progress' (originated -> exploring -> planned -> testing -> in_progress):")
	assert.Contains(t, msg, "- planned: priority_plan_ref: required")
	assert.Contains(t, msg, "- in_progress: criteria_refs: active test_case_refs required")
	assert.Contains(t, msg, testPromoteTipPrefix)
	assert.Less(t, strings.Index(msg, testPromoteRejectedHeading), strings.Index(msg, testPromoteAdditionalPathHeading))
	assert.Less(t, strings.Index(msg, testPromoteAdditionalPathHeading), strings.Index(msg, testPromoteTipPrefix))
}

func TestPromoteFullPathDiag_OperationalDynamic_MultiHopRefusalAndDryRun(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	criID := "CRI-FULLPATH-DYN-001"
	bliID := "BLI-FULLPATH-DYN-001"
	seedDraftBlockedPromoteBLI(t, provider, criID, bliID)

	_, err := executeObjectCommand(
		t, tempDir, provider,
		testPromoteCmdName, bliID,
		testPromoteFlagTo, objects.ObjectStatusInProgress,
	)
	require.Error(t, err)
	errMsg := err.Error()
	assert.Contains(t, errMsg, testPromoteRejectedHeading)
	assert.Contains(t, errMsg, "- originated:")
	assert.Contains(t, errMsg, "Additional unmet conditions along path to 'in_progress'")
	assert.Contains(t, errMsg, "- in_progress:")
	assert.Contains(t, errMsg, testPromoteTDDRedPhaseToken)
	assert.Equal(t, objects.ObjectStatusConceptual, readPromoteFullPathStatus(t, provider, bliID), "blocked promote must not mutate storage")

	out, dryErr := executeObjectCommandWithFormat(
		t, tempDir, provider, cli.FormatJSON,
		testPromoteCmdName, bliID,
		testPromoteFlagTo, objects.ObjectStatusInProgress,
		testPromoteFlagDryRun,
		testPromoteFlagFormat, testPromoteFormatJSON,
	)
	require.NoError(t, dryErr, "dry-run output: %s", out)

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal([]byte(out), &report), "raw output: %s", out)
	require.Len(t, report.Steps, 1)
	step := report.Steps[0]
	assert.Equal(t, promoteDryRunActionBlocked, step.Action)
	joinedBlockers := strings.Join(step.Blockers, "\n")
	assert.Contains(t, joinedBlockers, "originated:")
	assert.Contains(t, joinedBlockers, "[in_progress]")
	assert.Contains(t, joinedBlockers, testPromoteTDDRedPhaseToken)
	assert.Equal(t, objects.ObjectStatusConceptual, readPromoteFullPathStatus(t, provider, bliID), "dry-run promote must not mutate storage")
}

func TestPromoteFullPathDiag_NegativeBoundaries(t *testing.T) {
	cyclic := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "a"},
			{Value: "b"},
			{Value: "z"},
		},
		Transitions: []objects.Transition{
			{From: "a", To: "b", Manual: true},
			{From: "b", To: "a", Manual: true},
		},
	}
	assert.Nil(t, shortestForwardPromotePath(cyclic, "a", "z", promoteDryRunMaxHops), "cyclic graph must terminate and return nil for unreachable target")
	assert.Nil(t, shortestForwardPromotePath(nil, "a", "b", promoteDryRunMaxHops))
	assert.Nil(t, shortestForwardPromotePath(cyclic, "a", "a", promoteDryRunMaxHops))

	dedupPath := []string{
		objects.ObjectStatusOriginated,
		objects.ObjectStatusExploring,
		objects.ObjectStatusPlanned,
		objects.ObjectStatusInProgress,
	}
	deduped := collectRemainingPathFailures(
		dedupPath,
		map[string]string{objects.ObjectStatusExploring: "shared blocker"},
		func(_, next string) (string, bool) {
			if next == objects.ObjectStatusPlanned {
				return "shared blocker", true
			}
			return "later hop blocker", true
		},
	)
	require.Len(t, deduped, 1)
	assert.Equal(t, objects.ObjectStatusInProgress, deduped[0].Status)
	assert.Equal(t, "later hop blocker", deduped[0].Reason)

	tempDir, provider := setupRequirementsTestStorage(t)
	criID := "CRI-FULLPATH-NEG-001"
	bliID := "BLI-FULLPATH-NEG-001"
	seedDraftBlockedPromoteBLI(t, provider, criID, bliID)

	_, singleHopErr := executeObjectCommand(
		t, tempDir, provider,
		testPromoteCmdName, bliID,
		testPromoteFlagTo, objects.ObjectStatusOriginated,
	)
	require.Error(t, singleHopErr)
	assert.NotContains(t, singleHopErr.Error(), testPromoteAdditionalPathHeading)
	assert.Equal(t, objects.ObjectStatusConceptual, readPromoteFullPathStatus(t, provider, bliID))

	_, bareErr := executeObjectCommand(t, tempDir, provider, testPromoteCmdName, bliID)
	require.Error(t, bareErr)
	assert.NotContains(t, bareErr.Error(), testPromoteAdditionalPathHeading)
	assert.Equal(t, objects.ObjectStatusConceptual, readPromoteFullPathStatus(t, provider, bliID))
}
