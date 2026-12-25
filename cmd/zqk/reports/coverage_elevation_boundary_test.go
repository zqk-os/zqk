package reports

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingWriter struct {
	err error
}

func (f failingWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

type reportStorageCtx = storage.StorageContext

type boundaryReportStore struct {
	storage.ObjectStorageProvider
	objs    map[string]map[string]any
	readErr error
	listErr map[string]error
	listAll error
}

func (b *boundaryReportStore) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	if b.readErr != nil {
		return nil, b.readErr
	}
	obj, ok := b.objs[id]
	if !ok {
		return nil, errors.New("not found: " + id)
	}
	return obj, nil
}

func (b *boundaryReportStore) List(_ context.Context, _ *storage.SecurityContext, _ *reportStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if b.listAll != nil {
		return nil, b.listAll
	}
	if err, ok := b.listErr[filter.Kind]; ok && err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, obj := range b.objs {
		if filter.Kind != "" && obj[objects.FieldKeyKind] != filter.Kind {
			continue
		}
		out = append(out, obj)
	}
	return &storage.QueryResult{Objects: out}, nil
}

type stubROILister struct {
	byKind map[string][]map[string]any
	errBy  map[string]error
}

func (s stubROILister) ListKind(_ context.Context, kind string) ([]map[string]any, error) {
	if err, ok := s.errBy[kind]; ok && err != nil {
		return nil, err
	}
	return s.byKind[kind], nil
}

func TestReportsBoundary_RunPCS_EDD_Blockers_ContextErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cmd  *cobra.Command
		run  func(*cobra.Command, []string) error
	}{
		{"pcs", NewPCSCmd(), runPCS},
		{"edd", NewEDDCmd(), runEDD},
		{"blockers", NewBlockersCmd(), runBlockers},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_nil_cli_context", func(t *testing.T) {
			t.Parallel()
			tc.cmd.SetContext(context.Background())
			cli.SetContext(tc.cmd, nil)
			err := tc.run(tc.cmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to get context")
		})
	}
}

func TestReportsBoundary_ForecastFlagsAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("missing_flags_on_bare_command", func(t *testing.T) {
		bare := &cobra.Command{Use: "bare"}
		_, err := parseForecastFlags(bare)
		require.Error(t, err)
	})

	t.Run("missing_seed_flag_only", func(t *testing.T) {
		cmd := &cobra.Command{Use: "partial"}
		cmd.Flags().String(flagForecastPlan, "", "")
		cmd.Flags().String(flagForecastMilestone, "", "")
		cmd.Flags().Int(flagForecastRemaining, 5, "")
		cmd.Flags().Float64(flagForecastGrowth, 1.0, "")
		cmd.Flags().String(flagForecastPeriod, "week", "")
		cmd.Flags().String(flagForecastUnit, "backlog_item", "")
		cmd.Flags().String(flagForecastCSV, "", "")
		cmd.Flags().Int(flagForecastSimulations, 100, "")
		cmd.Flags().Int(flagForecastMinSamples, 3, "")
		_, err := parseForecastFlags(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), flagForecastSeed)
	})

	t.Run("negative_remaining_rejected", func(t *testing.T) {
		_, err := execForecastCmd(t, nil, "--remaining", "-2")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--remaining must be >= 0")
	})

	t.Run("malformed_csv_rejected", func(t *testing.T) {
		csvPath := filepath.Join(t.TempDir(), "bad.csv")
		require.NoError(t, fileutil.WriteFile(csvPath, []byte("not-a-number\n"), paths.FilePerm644))
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--csv", csvPath)
		require.Error(t, err)
	})
}

func TestReportsBoundary_ForecastStorageAndScopeErrors(t *testing.T) {
	t.Run("resolve_storage_no_project_root", func(t *testing.T) {
		tempDir := t.TempDir()
		origWd, err := fileutil.Getwd()
		require.NoError(t, err)
		defer func() { assert.NoError(t, os.Chdir(origWd)) }()
		require.NoError(t, os.Chdir(tempDir))
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", "")

		cmd := NewForecastCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(""))
		_, err = resolveForecastStorage(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")

		_, runErr := execForecastCmd(t, nil, "--plan", "PRI-MISSING")
		require.Error(t, runErr)
	})

	t.Run("resolve_storage_init_failure_and_success", func(t *testing.T) {
		badRoot := filepath.Join(t.TempDir(), "file-not-dir")
		require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm644))

		cmdBad := NewForecastCmd()
		cli.SetContext(cmdBad, cli.ContextForProjectRoot(badRoot))
		_, err := resolveForecastStorage(cmdBad)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to initialize storage")

		projRoot, sp := setupTestProject(t)
		require.NotNil(t, sp)
		cmdGood := NewForecastCmd()
		cli.SetContext(cmdGood, cli.ContextForProjectRoot(projRoot))
		deps, err := resolveForecastStorage(cmdGood)
		require.NoError(t, err)
		require.NotNil(t, deps)
		require.NotNil(t, deps.storage)
	})

	t.Run("wrong_kind_and_list_errors", func(t *testing.T) {
		sp := &boundaryReportStore{
			objs: map[string]map[string]any{
				"MIL-WRONG": {
					objects.FieldKeyID:   "MIL-WRONG",
					objects.FieldKeyKind: objects.KindMilestone,
				},
				"PRI-OK": {
					objects.FieldKeyID:   "PRI-OK",
					objects.FieldKeyKind: objects.KindPriorityPlan,
				},
			},
			listErr: map[string]error{
				objects.KindBacklogItem: errors.New("list bli boom"),
			},
		}

		_, err := execForecastCmd(t, sp, "--plan", "MIL-WRONG")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected")

		_, err = execForecastCmd(t, sp, "--plan", "PRI-OK")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list backlog items")

		_, err = execForecastCmd(t, sp, "--remaining", "3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list backlog_item objects")
	})
}

func TestReportsBoundary_ForecastHelperPredicates(t *testing.T) {
	t.Parallel()

	planLinked := stringSet([]string{" ", "backlog_item:BLI-LINKED", "BLI-PLAIN"})
	assert.Contains(t, planLinked, "BLI-LINKED")
	assert.Contains(t, planLinked, "BLI-PLAIN")

	assert.True(t, backlogItemBelongsToPlan(map[string]any{objects.FieldKeyID: "BLI-LINKED"}, "PRI-1", planLinked))
	assert.True(t, backlogItemBelongsToPlan(map[string]any{objects.FieldKeyPriorityPlanRefs: []any{"priority_plan:PRI-1", " ", 42}}, "PRI-1", nil))
	assert.False(t, backlogItemBelongsToPlan(map[string]any{objects.FieldKeyID: "BLI-OTHER"}, "PRI-1", planLinked))

	milLinked := stringSet([]string{"milestone:BLI-MLINK"})
	assert.True(t, backlogItemBelongsToMilestone(map[string]any{objects.FieldKeyID: "BLI-MLINK"}, "MIL-1", milLinked))
	assert.True(t, backlogItemBelongsToMilestone(map[string]any{objects.FieldKeyMilestoneRef: "milestone:MIL-1"}, "MIL-1", nil))
	assert.False(t, backlogItemBelongsToMilestone(map[string]any{objects.FieldKeyID: "BLI-NONE"}, "MIL-1", nil))

	assert.False(t, matchesRefID("PRI-OTHER", "PRI-1"))
	assert.Equal(t, []string{"A"}, extractRefList([]string{"A"}))
	assert.Equal(t, []string{"B"}, extractRefList([]any{" B ", "", 123}))
	assert.Nil(t, extractRefList(123))

	assert.True(t, isForecastTerminal(map[string]any{objects.FieldKeyStatus: "canceled"}))
	assert.False(t, isForecastTerminal(map[string]any{objects.FieldKeyStatus: "in_progress"}))
	assert.True(t, isForecastCompleted(map[string]any{objects.FieldKeyStatus: "done"}))
	assert.False(t, isForecastCompleted(map[string]any{objects.FieldKeyStatus: "in_progress"}))
}

func TestReportsBoundary_ForecastTimestampExtraction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)

	ts, ok := parseAnyTimestamp(now)
	assert.True(t, ok)
	assert.Equal(t, now, ts)

	_, ok = parseAnyTimestamp(time.Time{})
	assert.False(t, ok)
	_, ok = parseAnyTimestamp("   ")
	assert.False(t, ok)
	_, ok = parseAnyTimestamp("not-a-timestamp")
	assert.False(t, ok)
	_, ok = parseAnyTimestamp(999)
	assert.False(t, ok)

	tsDate, ok := parseAnyTimestamp("2026-05-10")
	assert.True(t, ok)
	assert.Equal(t, 2026, tsDate.Year())

	objHistory := map[string]any{
		objects.FieldKeyStatusHistory: []any{
			map[string]any{"status": "in_progress", "timestamp": "2026-05-01T00:00:00Z"},
			map[string]any{"status": "done", "timestamp": "2026-05-05T10:30:00Z"},
		},
	}
	gotHist, ok := extractCompletionTime(objHistory)
	require.True(t, ok)
	assert.Equal(t, 5, gotHist.Day())

	gotUpd, ok := extractCompletionTime(map[string]any{objects.FieldKeyUpdatedAt: "2026-05-06T00:00:00Z"})
	require.True(t, ok)
	assert.Equal(t, 6, gotUpd.Day())

	gotCrt, ok := extractCompletionTime(map[string]any{objects.FieldKeyCreatedAt: "2026-05-07T00:00:00Z"})
	require.True(t, ok)
	assert.Equal(t, 7, gotCrt.Day())

	_, ok = extractCompletionTime(map[string]any{})
	assert.False(t, ok)
}

func TestReportsBoundary_QuickEdgeCasesAndErrors(t *testing.T) {
	projectRoot, baseStore := setupTestProject(t)
	require.NotNil(t, baseStore)

	t.Run("owner_fallback_and_question_truncation_and_blocking_refs", func(t *testing.T) {
		assert.Equal(t, "ACC-OWNER", quickReportOwner(map[string]any{objects.FieldKeyOwnerRef: "ACC-OWNER"}))
		assert.Equal(t, "ACC-UPD", quickReportOwner(map[string]any{objects.FieldKeyUpdatedBy: "ACC-UPD", objects.FieldKeyOwnerRef: "ACC-OWNER"}))

		longQuestion := strings.Repeat("Q", 80)
		sp := &boundaryReportStore{
			objs: map[string]map[string]any{
				"QUE-LONG": {
					objects.FieldKeyID:                    "QUE-LONG",
					objects.FieldKeyKind:                  quickKindQuestion,
					objects.FieldKeyStatus:                quickStatusOpen,
					objects.FieldKeyQuestionText:          longQuestion,
					objects.FieldKeyOwnerRef:              "ACC-FALLBACK",
					objects.FieldKeyBlockingMilestoneRefs: []any{"MIL-1", "MIL-2"},
				},
				"MIL-OVERDUE": {
					objects.FieldKeyID:         "MIL-OVERDUE",
					objects.FieldKeyKind:       quickKindMilestone,
					objects.FieldKeyStatus:     quickStatusInProgress,
					objects.FieldKeyTitle:      "Past Due",
					objects.FieldKeyTargetDate: "2020-01-01",
					objects.FieldKeyOwnerRef:   "ACC-OWNER",
				},
			},
		}

		cmdQ := createQuickTestCommand(t, projectRoot, sp)
		var outQ bytes.Buffer
		cmdQ.SetContext(pkgctx.WithCommandOutputWriter(cmdQ.Context(), &outQ))
		require.NoError(t, cmdQ.Flags().Set("preset", presetQuestions))
		require.NoError(t, runQuick(cmdQ, nil))
		assert.Contains(t, outQ.String(), "...")
		assert.Contains(t, outQ.String(), "Blocking 2 milestone(s)")

		cmdM := createQuickTestCommand(t, projectRoot, sp)
		var outM bytes.Buffer
		cmdM.SetContext(pkgctx.WithCommandOutputWriter(cmdM.Context(), &outM))
		require.NoError(t, cmdM.Flags().Set("preset", presetMilestonesOverdue))
		require.NoError(t, cmdM.Flags().Set("strict", "true"))
		err := runQuick(cmdM, nil)
		require.Error(t, err)
		var exitErr errExitCode
		assert.ErrorAs(t, err, &exitErr)
	})

	t.Run("flag_storage_and_output_errors", func(t *testing.T) {
		bare := &cobra.Command{Use: "bare-quick"}
		baseCtx := pkgctx.NewSystemContext()
		bare.SetContext(cli.WithStorageProvider(baseCtx, &boundaryReportStore{}))
		cli.SetContext(bare, cli.ContextForProjectRoot(projectRoot))
		require.Error(t, runQuick(bare, nil))

		failStore := &boundaryReportStore{listAll: errors.New("storage list failed")}
		cmdQ := createQuickTestCommand(t, projectRoot, failStore)
		require.NoError(t, cmdQ.Flags().Set("preset", presetQuestions))
		err := runQuick(cmdQ, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list questions")

		cmdM := createQuickTestCommand(t, projectRoot, failStore)
		require.NoError(t, cmdM.Flags().Set("preset", presetMilestonesOverdue))
		err = runQuick(cmdM, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list milestones")

		cmdW := createQuickTestCommand(t, projectRoot, &boundaryReportStore{})
		cmdW.SetContext(pkgctx.WithCommandOutputWriter(cmdW.Context(), failingWriter{err: errors.New("write boom")}))
		err = outputQuickAndExit(cmdW, map[string]any{"preset": "questions"}, 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "write boom")
	})
}

func TestReportsBoundary_ROIListerAndCollectorsErrors(t *testing.T) {
	t.Parallel()

	t.Run("processor_lister_nil_and_errors", func(t *testing.T) {
		objs, err := (processorROILister{}).ListKind(context.Background(), objects.KindBacklogItem)
		require.NoError(t, err)
		assert.Nil(t, objs)

		unknownStore := &boundaryReportStore{listAll: errors.New("Unknown Object Kind: widget")}
		cmdUnknown := NewROICmd()
		cmdUnknown.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), unknownStore))
		cli.SetContext(cmdUnknown, cli.ContextForProjectRoot(t.TempDir()))
		procUnknown, err := cli.NewProcessor(cmdUnknown)
		require.NoError(t, err)
		objs, err = (processorROILister{proc: procUnknown}).ListKind(context.Background(), "widget")
		require.NoError(t, err)
		assert.Nil(t, objs)

		errStore := &boundaryReportStore{listAll: errors.New("disk IO failure")}
		cmdErr := NewROICmd()
		cmdErr.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), errStore))
		cli.SetContext(cmdErr, cli.ContextForProjectRoot(t.TempDir()))
		procErr, err := cli.NewProcessor(cmdErr)
		require.NoError(t, err)
		_, err = (processorROILister{proc: procErr}).ListKind(context.Background(), objects.KindPolicy)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list policy objects")
	})

	t.Run("collectors_error_propagation_and_governance_counts", func(t *testing.T) {
		for _, kind := range []string{objects.KindBacklogItem, objects.KindPriorityPlan, objects.KindCriteria} {
			_, err := collectROIVerifiedClosures(context.Background(), stubROILister{
				errBy: map[string]error{kind: errors.New("boom-" + kind)},
			}, time.Time{})
			require.Error(t, err)
		}

		for _, kind := range []string{objects.KindTechnicalDebt, objects.KindPolicy, objects.KindValidationRule} {
			_, err := collectROIDefectPrevention(context.Background(), "", stubROILister{
				errBy: map[string]error{kind: errors.New("boom-" + kind)},
			})
			require.Error(t, err)
		}

		lister := stubROILister{
			byKind: map[string][]map[string]any{
				objects.KindBacklogItem: {
					{objects.FieldKeyStatus: quickStatusComplete, roiFieldQASuccess: true},
					{objects.FieldKeyStatus: quickStatusComplete, objects.FieldKeyCriteriaRefs: []string{"CRIT-1"}},
					{objects.FieldKeyStatus: quickStatusComplete, objects.FieldKeyCriteriaRefs: []any{"CRIT-2"}},
					{objects.FieldKeyStatus: quickStatusInProgress},
				},
				objects.KindPriorityPlan: {
					{objects.FieldKeyStatus: quickStatusComplete},
					{objects.FieldKeyStatus: objects.ObjectStatusActive},
				},
				objects.KindCriteria: {
					{objects.FieldKeyStatus: quickStatusValidated},
					{objects.FieldKeyStatus: quickStatusOpen},
				},
				objects.KindTechnicalDebt: {
					{objects.FieldKeyStatus: roiStatusResolved},
					{objects.FieldKeyStatus: quickStatusOpen},
				},
				objects.KindPolicy: {
					{objects.FieldKeyStatus: "active"},
					{objects.FieldKeyStatus: roiStatusArchived},
					{objects.FieldKeyStatus: roiStatusDeprecated},
				},
				objects.KindValidationRule: {
					{objects.FieldKeyStatus: "approved"},
					{objects.FieldKeyStatus: roiStatusArchived},
				},
			},
		}

		var nilCtx context.Context
		rep, err := collectROISummaryWithFleet(nilCtx, "", lister, "", time.Time{}, time.Now().UTC(), false, nil)
		require.NoError(t, err)
		assert.Equal(t, "all", rep.SinceWindow)
		assert.Empty(t, rep.SinceUTC)
		assert.Equal(t, 1, rep.VerifiedClosures.PriorityPlansComplete)
		assert.Equal(t, 1, rep.VerifiedClosures.CriteriaValidated)
		assert.Equal(t, 1, rep.DefectPrevention.ActivePolicies)
		assert.Equal(t, 1, rep.DefectPrevention.ActiveValidationRules)
	})
}

func TestReportsBoundary_ROIHelpersAndFlagErrors(t *testing.T) {
	t.Run("helper_boundaries", func(t *testing.T) {
		assert.Equal(t, "", stringField(nil, "k"))
		assert.False(t, hasVerifiedClosureProof(nil))
		assert.False(t, hasVerifiedClosureProof(map[string]any{}))
		assert.True(t, hasVerifiedClosureProof(map[string]any{roiFieldQASuccess: true}))
		assert.True(t, hasVerifiedClosureProof(map[string]any{objects.FieldKeyCriteriaRefs: []string{"C-1"}}))
		assert.True(t, hasVerifiedClosureProof(map[string]any{objects.FieldKeyCriteriaRefs: []any{"C-2"}}))

		now := time.Now().UTC()
		assert.True(t, isTimestampInSinceWindow("", now))
		assert.True(t, isTimestampInSinceWindow("not-rfc3339", now))
		assert.True(t, isTimestampInSinceWindow("2020-01-01T00:00:00Z", time.Time{}))
		assert.True(t, isObjectInSinceWindow(map[string]any{}, now))
		assert.True(t, isObjectInSinceWindow(map[string]any{roiFieldUpdatedAt: now.Format(time.RFC3339)}, now.Add(-time.Hour)))
		assert.True(t, isObjectInSinceWindow(map[string]any{}, time.Time{}))

		assert.False(t, isResolvedDebtStatus("open"))
		assert.True(t, isResolvedDebtStatus(roiStatusMitigated))
		assert.False(t, isActiveGovernanceStatus(roiStatusArchived))
		assert.False(t, isActiveGovernanceStatus(roiStatusDeprecated))
		assert.True(t, isActiveGovernanceStatus("active"))

		assert.False(t, isSymlinkPath(" "))
		sav, summary := collectRepoTokenSavingsAndCompliance(" ", now)
		assert.False(t, sav.TelemetryAvailable)
		assert.Equal(t, 0, summary.TotalSearchInvocations)

		var merged map[string]int
		mergeRedactedToolCounts(&merged, map[string]int{"grep": 2, "zero": 0, "neg": -1})
		assert.Equal(t, map[string]int{"grep": 2}, merged)
		assert.Nil(t, buildROITopIntercepted(nil))
		top := buildROITopIntercepted(map[string]int{"rg": 3, "grep": 3, "find": 5, "skip": 0})
		require.Len(t, top, 3)
		assert.Equal(t, "find", top[0].Tool)
		assert.Equal(t, "grep", top[1].Tool)
		assert.Equal(t, "rg", top[2].Tool)

		inv, fail := readCommandMetricsSummary("")
		assert.Equal(t, 0, inv+fail)
		_, ok := readAmbientRollupSafe("")
		assert.False(t, ok)

		dirRoot := t.TempDir()
		rollupDir := filepath.Join(dirRoot, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
		require.NoError(t, fileutil.MkdirAll(rollupDir, paths.DirPerm755))
		_, ok = readAmbientRollupSafe(dirRoot)
		assert.False(t, ok)

		_, err := validateROIRepoPaths([]string{filepath.Join(t.TempDir(), "does-not-exist")})
		require.Error(t, err)
	})

	t.Run("runROI_missing_flags_and_resolve_root_fallback", func(t *testing.T) {
		bare := &cobra.Command{Use: "bare-roi"}
		require.Error(t, runROI(bare, nil))
		bare.Flags().String(flagROISince, "30d", "")
		require.Error(t, runROI(bare, nil))
		bare.Flags().Bool(flagROIBenchmark, false, "")
		require.Error(t, runROI(bare, nil))

		resolvedRoot := resolveROIProjectRoot(&cobra.Command{Use: "no-ctx"})
		assert.IsType(t, "", resolvedRoot)

		tbl := formatROITable(ROISummaryReport{
			ReportType:      "roi",
			TelemetryStatus: roiStatusNoTelemetry,
			SinceWindow:     "all",
			GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		})
		assert.Contains(t, tbl, "Ambient Rollup:               no_telemetry")
		assert.Contains(t, tbl, "Search Invocations:           0 (no_telemetry)")
	})
}
