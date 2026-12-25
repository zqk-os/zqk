package scenario

import (
	"bytes"
	stdcontext "context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubScenarioStorage struct {
	storage.ObjectStorageProvider
	createFn func(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	readFn   func(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	updateFn func(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
}

func (s *stubScenarioStorage) Create(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *stubScenarioStorage) Read(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, errors.New("not found")
}

func (s *stubScenarioStorage) Update(ctx stdcontext.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func testDiscardLogger() logging.Logger {
	return logging.NewLogger(io.Discard, logging.DebugLevel, logging.NewJSONFormatter(pkgctx.NewSystemContext()))
}

func newStubScenarioEnv(t *testing.T) (string, *stubScenarioStorage) {
	t.Helper()
	return t.TempDir(), &stubScenarioStorage{}
}

func TestApplyScenarioBundle_NilContextAndFixtureError(t *testing.T) {
	t.Parallel()

	root, stub := newStubScenarioEnv(t)
	minimal := `
api_version: v1
kind: scenario_bundle
metadata:
  name: nil-ctx-test
objects: {}
`
	// Passing nil context exercises default Background() normalization.
	var nilCtx stdcontext.Context
	summary, err := ApplyScenarioBundle(nilCtx, root, bytes.NewBufferString(minimal), ApplyObjectsOnly, &ApplyOptions{Storage: stub})
	require.NoError(t, err)
	assert.Equal(t, "nil-ctx-test", summary.BundleName)

	badFixture := `
api_version: v1
kind: scenario_bundle
metadata:
  name: bad-fixture
objects:
  fixtures:
    scheduler_jobs:
      - id_hint: SCH-MISSING-TEMPLATE
`
	_, err = ApplyScenarioBundle(stdcontext.Background(), root, bytes.NewBufferString(badFixture), ApplyObjectsOnly, &ApplyOptions{Storage: stub})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing template")
}

func TestApplyScenarioBundle_StepsStreamModesAndFailure(t *testing.T) {
	t.Parallel()

	root, stub := newStubScenarioEnv(t)
	okBundle := `
api_version: v1
kind: scenario_bundle
metadata:
  name: steps-ok
objects: {}
steps:
  - id: step-ok
    description: echo test
    commands:
      - "echo step-out"
`
	var outBuf, errBuf bytes.Buffer
	summary, err := ApplyScenarioBundle(stdcontext.Background(), root, bytes.NewBufferString(okBundle), ApplyObjectsAndSteps, &ApplyOptions{
		Storage:    stub,
		StepStdout: &outBuf,
		StepStderr: &errBuf,
	})
	require.NoError(t, err)
	assert.Equal(t, "steps-ok", summary.BundleName)
	assert.Contains(t, outBuf.String(), "step-out")

	// Also exercise stdout-only, stderr-only, and CombinedOutput (both nil) paths.
	bundle := &Bundle{
		Metadata: BundleMeta{Name: "stream-variants"},
		Steps:    []BundleStep{{Commands: []string{"echo hello"}}},
	}
	var onlyOut, onlyErr bytes.Buffer
	require.NoError(t, executeBundleSteps(stdcontext.Background(), root, bundle, testDiscardLogger(), &onlyOut, nil))
	assert.Contains(t, onlyOut.String(), "hello")
	require.NoError(t, executeBundleSteps(stdcontext.Background(), root, bundle, testDiscardLogger(), nil, &onlyErr))
	require.NoError(t, executeBundleSteps(stdcontext.Background(), root, bundle, testDiscardLogger(), nil, nil))

	failBundle := `
api_version: v1
kind: scenario_bundle
metadata:
  name: steps-fail
objects: {}
steps:
  - id: step-fail
    commands:
      - "exit 3"
`
	var failOut bytes.Buffer
	summaryFail, err := ApplyScenarioBundle(stdcontext.Background(), root, bytes.NewBufferString(failBundle), ApplyObjectsAndSteps, &ApplyOptions{
		Storage:    stub,
		StepStdout: &failOut,
	})
	require.Error(t, err)
	assert.NotNil(t, summaryFail)
	assert.Contains(t, err.Error(), "step-fail")
}

func TestApplyScenarioBundle_NonFatalSummaryWarningAndWriteErrors(t *testing.T) {
	t.Parallel()

	t.Run("nonfatal_emit_warning_when_scenarios_blocked", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))
		// Block .zqk/scenarios with a regular file so EmitScenarioSummary fails non-fatally.
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, paths.ProjectDataDir, "scenarios"), []byte("blocker")))

		stub := &stubScenarioStorage{}
		yml := "api_version: v1\nkind: scenario_bundle\nmetadata:\n  name: blocked-summary\nobjects: {}\n"
		summary, err := ApplyScenarioBundle(stdcontext.Background(), root, bytes.NewBufferString(yml), ApplyObjectsOnly, &ApplyOptions{Storage: stub})
		require.NoError(t, err)
		assert.Equal(t, "blocked-summary", summary.BundleName)
	})

	t.Run("emit_summary_atomic_write_error_on_dir_collision", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		summaryDir, err := scenarioSummaryDir(root, "dir-collision")
		require.NoError(t, err)
		require.NoError(t, fileutil.EnsureDir(filepath.Join(summaryDir, "scenario-summary.json")))

		err = EmitScenarioSummary(root, &BundleSummary{BundleName: "dir-collision"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "write")
	})

	t.Run("best_effort_emit_swallows_error", func(t *testing.T) {
		t.Parallel()
		emitScenarioSummaryBestEffort("", &BundleSummary{BundleName: "ignored"})
	})
}

func TestApplyTraceabilityEmptySlicesAndKinds(t *testing.T) {
	t.Parallel()

	ctx := stdcontext.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	stub := &stubScenarioStorage{}
	summary := newBundleSummary(t.TempDir(), "empty-slices")
	emptyBundle := &Bundle{}
	logger := testDiscardLogger()

	allKinds := []string{
		objects.KindGoal,
		objects.KindCriteria,
		objects.KindRequirement,
		objects.KindTestCase,
		objects.KindBacklogItem,
		objects.KindDocEntry,
		objects.KindConvergenceSession,
	}
	for _, kind := range allKinds {
		require.NoError(t, applyTraceabilityKind(ctx, stub, secCtx, summary.ProjectRoot, emptyBundle, summary, kind, logger))
	}

	require.NoError(t, applyGoals(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyRequirements(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyCriteria(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyTestCases(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyBacklogItems(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyDocEntries(ctx, stub, secCtx, nil, summary))
	require.NoError(t, applyConvergenceSessions(ctx, stub, secCtx, nil, summary))
}

func TestLinkCriteriaWithRetry_BranchesAndBundleError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := stdcontext.Background()

	t.Run("retries_on_object_not_found_and_succeeds", func(t *testing.T) {
		t.Parallel()
		calls := 0
		var updated []string
		stub := &stubScenarioStorage{
			readFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
				calls++
				if calls == 1 {
					return nil, errors.New("object not found")
				}
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyCriteriaRefs: []string{}}, nil
			},
			updateFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
				updated, _ = updates[objects.FieldKeyCriteriaRefs].([]string)
				return nil
			},
		}
		summary := &BundleSummary{
			ProjectRoot:        root,
			BundleName:         "retry-ok",
			CreatedCriteriaIDs: []string{"CRIT-RETRY-1"},
			HintToID:           map[string]string{"REQ-RETRY-1": "REQ-RETRY-1"},
		}
		templates := []CriteriaTemplate{{ID: "CRIT-RETRY-1", RequirementRef: "REQ-RETRY-1"}}
		require.NoError(t, linkCriteriaWithRetry(ctx, stub, secCtx, root, templates, summary))
		assert.Equal(t, 2, calls)
		assert.Equal(t, []string{"CRIT-RETRY-1"}, updated)
	})

	t.Run("returns_non_not_found_error_without_retry", func(t *testing.T) {
		t.Parallel()
		calls := 0
		stub := &stubScenarioStorage{
			readFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
				calls++
				return nil, errors.New("permission denied")
			},
		}
		summary := &BundleSummary{
			ProjectRoot:        root,
			BundleName:         "retry-perm",
			CreatedCriteriaIDs: []string{"CRIT-PERM-1"},
			HintToID:           map[string]string{},
		}
		templates := []CriteriaTemplate{{ID: "CRIT-PERM-1", RequirementRef: "REQ-PERM-1"}}
		err := linkCriteriaWithRetry(ctx, stub, secCtx, root, templates, summary)
		require.Error(t, err)
		assert.Equal(t, 1, calls)
		assert.Contains(t, err.Error(), "permission denied")
	})

	t.Run("applyBundleTraceability_propagates_linkCriteriaWithRetry_error", func(t *testing.T) {
		t.Parallel()
		stub := &stubScenarioStorage{
			createFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
				return nil
			},
			readFn: func(_ stdcontext.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
				return nil, errors.New("storage failure")
			},
		}
		bundle := &Bundle{
			Metadata: BundleMeta{Name: "link-err"},
			Objects: BundleObjects{
				Criteria: []CriteriaTemplate{{
					ID:             "CRIT-LINK-ERR-1",
					Title:          "Criteria with failing link",
					RequirementRef: "REQ-MISSING-1",
				}},
			},
		}
		summary := newBundleSummary(root, "link-err")
		err := applyBundleTraceability(ctx, stub, secCtx, root, bundle, summary, testDiscardLogger())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "storage failure")
	})
}

func TestCreateOrderHelpers_BoundaryBranches(t *testing.T) {
	t.Parallel()

	emptyIdx := &objects.SpecIndex{}
	targets := getRefTargetKinds(emptyIdx, "unknown_custom_kind", map[string]bool{"goal": true})
	assert.Empty(t, targets)

	order := defaultCreateOrder([]string{objects.KindGoal, "custom_extension_kind"})
	assert.Equal(t, []string{objects.KindGoal, "custom_extension_kind"}, order)
}
