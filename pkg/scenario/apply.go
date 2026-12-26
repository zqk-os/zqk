package scenario

import (
	stdcontext "context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// applyCacheCheckerMu serializes global storage.SetCacheChecker swaps across concurrent ApplyScenarioBundle calls.
var applyCacheCheckerMu sync.Mutex

// ApplyOptions optional overrides for ApplyScenarioBundle (e.g. use existing storage in tests).
type ApplyOptions struct {
	Storage           storage.ObjectStorageProvider // if set, use instead of creating storage from projectRoot
	StepStdout        io.Writer                     // when set, step command stdout is written here (e.g. CLI stdout)
	StepStderr        io.Writer                     // when set, step command stderr is written here (e.g. CLI stderr)
	TargetObjectID    string                        // root object that anchors this scenario bundle (e.g. REQ-*, GOAL-*)
	TargetKind        string                        // kind of the root anchor object
	TargetTitle       string                        // title of the anchor object
	TargetPreExisted  bool                          // whether target object already existed in kernel
	LinkedExistingIDs []string                      // existing objects linked into this trace pipeline
	LinkageNote       string                        // human/agent-readable explanation of linkage
}

// BundleSummary describes the result of applying a bundle.
type BundleSummary struct {
	ProjectRoot string `json:"project_root"`
	BundleName  string `json:"bundle_name"`

	// Target/Anchor context (when bundle is generated for or linked to existing kernel objects).
	TargetObjectID    string   `json:"target_object_id,omitempty"`
	TargetKind        string   `json:"target_kind,omitempty"`
	TargetTitle       string   `json:"target_title,omitempty"`
	TargetPreExisted  bool     `json:"target_pre_existed,omitempty"`
	LinkedExistingIDs []string `json:"linked_existing_ids,omitempty"`
	LinkageNote       string   `json:"linkage_note,omitempty"`

	// Created object IDs by kind.
	CreatedSchedulerJobIDs       []string `json:"created_scheduler_job_ids,omitempty"`
	CreatedGoalIDs               []string `json:"created_goal_ids,omitempty"`
	CreatedRequirementIDs        []string `json:"created_requirement_ids,omitempty"`
	CreatedCriteriaIDs           []string `json:"created_criteria_ids,omitempty"`
	CreatedBacklogItemIDs        []string `json:"created_backlog_item_ids,omitempty"`
	CreatedTestCaseIDs           []string `json:"created_test_case_ids,omitempty"`
	CreatedDocEntryIDs           []string `json:"created_doc_entry_ids,omitempty"`
	CreatedConvergenceSessionIDs []string `json:"created_convergence_session_ids,omitempty"`

	// HintToID maps any id_hint used in the bundle to the final object ID.
	HintToID map[string]string `json:"hint_to_id,omitempty"`
}

// ApplyScenarioBundle parses and applies a scenario bundle to the given project.
//
// First-pass implementation:
//   - Parses the bundle from r.
//   - Creates scheduler_job fixtures via FileObjectStorage using the provided project root.
//   - Returns a BundleSummary with IDs and hint mappings.
//   - Does not yet handle requirements/criteria/backlog/test_case objects or steps.
//
// This keeps behavior narrow but immediately useful for persistence and
// scheduler-related bundles while we evolve the full traceability surface.
func ApplyScenarioBundle(ctx stdcontext.Context, projectRoot string, r io.Reader, mode ApplyMode, opts ...*ApplyOptions) (*BundleSummary, error) {
	if ctx == nil {
		ctx = stdcontext.Background()
	}
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("projectRoot is required")
	}
	// Canonicalize to an absolute path so CAS index queues (keyed by project root)
	// are flushed consistently even when callers pass ".".
	if abs, err := filepath.Abs(projectRoot); err == nil && abs != emptyValue {
		projectRoot = abs
	}

	bundle, err := LoadBundle(r)
	if err != nil {
		return nil, err
	}

	// For now we only support object application; steps are ignored but we log
	// the fact that they were present so callers are not surprised.
	if mode != ApplyObjectsOnly && mode != ApplyObjectsAndSteps {
		return nil, errfmt.Errorf("unsupported apply mode: %d", mode)
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	storageProvider, cleanupStorage, err := resolveApplyStorage(ctx, projectRoot, opts...)
	if err != nil {
		return nil, err
	}
	defer cleanupStorage()

	secCtx := pkgctx.NewSystemSecurityContext()
	summary := newBundleSummary(projectRoot, bundle.Metadata.Name, opts...)

	// Fixtures: scheduler_jobs (first so HintToID is populated for any refs from traceability objects)
	if len(bundle.Objects.Fixtures.SchedulerJobs) > 0 {
		if err := applySchedulerJobFixtures(ctx, storageProvider, secCtx, bundle.Objects.Fixtures.SchedulerJobs, summary); err != nil {
			return nil, err
		}
	}

	if err := applyBundleTraceability(ctx, storageProvider, secCtx, projectRoot, bundle, summary, logger); err != nil {
		return nil, err
	}

	if err := EmitScenarioSummary(projectRoot, summary); err != nil {
		logging.Fluent(logger).Warn("Failed to write scenario summary (non-fatal)").
			WithError(err).
			String("bundle_name", summary.BundleName).
			Log()
	}

	// Steps: when requested, execute bundle.Steps after objects are applied and summary is written.
	if mode == ApplyObjectsAndSteps && len(bundle.Steps) > 0 {
		var stepOut, stepErr io.Writer
		if len(opts) > 0 && opts[0] != nil {
			stepOut, stepErr = opts[0].StepStdout, opts[0].StepStderr
		}
		if err := executeBundleSteps(ctx, projectRoot, bundle, logger, stepOut, stepErr); err != nil {
			return summary, err
		}
	}

	return summary, nil
}

func resolveApplyStorage(ctx stdcontext.Context, projectRoot string, opts ...*ApplyOptions) (storage.ObjectStorageProvider, func(), error) {
	if len(opts) > 0 && opts[0] != nil && opts[0].Storage != nil {
		return opts[0].Storage, func() {}, nil
	}
	var storageProvider storage.ObjectStorageProvider
	var err error
	storageProvider, err = storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return nil, nil, errfmt.Errorf("create storage for project root %q: %w", projectRoot, err)
	}
	cleanup := func() {
		// Ensure we don't leak background workers after apply, which can race with
		// t.TempDir() cleanup in unit tests.
		if s, ok := storageProvider.(interface {
			Shutdown(stdcontext.Context) error
		}); ok {
			ctx2, cancel := stdcontext.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if shutdownErr := s.Shutdown(ctx2); shutdownErr != nil {
				logging.LogSwallowedError(shutdownErr)
			}
		}
	}
	return storageProvider, cleanup, nil
}

func newBundleSummary(projectRoot, bundleName string, opts ...*ApplyOptions) *BundleSummary {
	summary := &BundleSummary{
		ProjectRoot: projectRoot,
		BundleName:  bundleName,
		HintToID:    make(map[string]string),
	}
	if len(opts) > 0 && opts[0] != nil {
		summary.TargetObjectID = opts[0].TargetObjectID
		summary.TargetKind = opts[0].TargetKind
		summary.TargetTitle = opts[0].TargetTitle
		summary.TargetPreExisted = opts[0].TargetPreExisted
		summary.LinkedExistingIDs = opts[0].LinkedExistingIDs
		summary.LinkageNote = opts[0].LinkageNote
	}
	return summary
}

func emitScenarioSummaryBestEffort(projectRoot string, summary *BundleSummary) {
	if err := EmitScenarioSummary(projectRoot, summary); err != nil {
		logging.LogSwallowedError(err)
	}
}

func applyBundleTraceability(
	ctx stdcontext.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	bundle *Bundle,
	summary *BundleSummary,
	logger logging.Logger,
) error {
	// Traceability: create order derived from spec index (dependencies first; cycles broken with deferred ref updates).
	// Set a cache checker so ref validation accepts IDs we've already created in this apply (avoids CAS index
	// visibility delay when creating requirement/criteria/test_case/backlog_item that reference each other).
	applyCacheCheckerMu.Lock()
	createdIDsChecker := makeCreatedIDsCacheChecker(summary)
	prevChecker := storage.GetCacheChecker()
	storage.SetCacheChecker(createdIDsChecker)
	defer func() {
		storage.SetCacheChecker(prevChecker)
		applyCacheCheckerMu.Unlock()
	}()

	bundleKinds := bundleTraceabilityKinds(bundle)
	createOrder, _, err := CreateOrderFromSpecIndex(projectRoot, bundleKinds)
	if err != nil {
		return err
	}
	for _, kind := range createOrder {
		if err := applyTraceabilityKind(ctx, storageProvider, secCtx, projectRoot, bundle, summary, kind, logger); err != nil {
			emitScenarioSummaryBestEffort(projectRoot, summary)
			return err
		}
	}

	// Deferred ref updates rely on referenced objects being visible via CAS indexes.
	// On larger workspaces those indexes can lag behind; flush once here with a
	// longer timeout so we don't fail mid-apply with "object not found".
	if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, 15*time.Second); flushErr != nil {
		emitScenarioSummaryBestEffort(projectRoot, summary) // best-effort for debugging
		return errfmt.Newf("CAS index flush before deferred refs failed").Wrap(flushErr)
	}
	if len(bundle.Objects.Criteria) > 0 {
		if updateErr := linkCriteriaWithRetry(ctx, storageProvider, secCtx, projectRoot, bundle.Objects.Criteria, summary); updateErr != nil {
			emitScenarioSummaryBestEffort(projectRoot, summary)
			return updateErr
		}
	}
	return nil
}

func applyTraceabilityKind(
	ctx stdcontext.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	bundle *Bundle,
	summary *BundleSummary,
	kind string,
	logger logging.Logger,
) error {
	switch kind {
	case objects.KindGoal:
		if len(bundle.Objects.Goals) == 0 {
			return nil
		}
		if err := applyGoals(ctx, storageProvider, secCtx, bundle.Objects.Goals, summary); err != nil {
			return err
		}
		// Flush CAS index so requirement goal_refs validation can resolve goals.
		if flushErr := caspkg.FlushKindListingIndexForProjectRootWithTimeout(projectRoot, objects.KindGoal, 15*time.Second); flushErr != nil {
			logging.Fluent(logger).Warn("CAS flush after goals failed (requirement refs may fail)").
				WithError(flushErr).
				Log()
		}
	case objects.KindCriteria:
		if len(bundle.Objects.Criteria) == 0 {
			return nil
		}
		if err := applyCriteria(ctx, storageProvider, secCtx, bundle.Objects.Criteria, summary); err != nil {
			return err
		}
		// Flush so requirement criteria_refs validation can resolve criteria.
		flushKind(projectRoot, objects.KindCriteria, logger)
	case objects.KindRequirement:
		if len(bundle.Objects.Requirements) == 0 {
			return nil
		}
		if err := applyRequirements(ctx, storageProvider, secCtx, bundle.Objects.Requirements, summary); err != nil {
			return err
		}
		flushKind(projectRoot, objects.KindRequirement, logger)
	case objects.KindTestCase:
		if len(bundle.Objects.TestCases) == 0 {
			return nil
		}
		if err := applyTestCases(ctx, storageProvider, secCtx, bundle.Objects.TestCases, summary); err != nil {
			return err
		}
		flushKind(projectRoot, objects.KindTestCase, logger)
	case objects.KindBacklogItem:
		if len(bundle.Objects.BacklogItems) == 0 {
			return nil
		}
		if err := applyBacklogItems(ctx, storageProvider, secCtx, bundle.Objects.BacklogItems, summary); err != nil {
			return err
		}
		flushKind(projectRoot, objects.KindBacklogItem, logger)
	case objects.KindDocEntry:
		if len(bundle.Objects.DocEntries) == 0 {
			return nil
		}
		if err := applyDocEntries(ctx, storageProvider, secCtx, bundle.Objects.DocEntries, summary); err != nil {
			return err
		}
		flushKind(projectRoot, objects.KindDocEntry, logger)
	case objects.KindConvergenceSession:
		if len(bundle.Objects.ConvergenceSessions) == 0 {
			return nil
		}
		if err := applyConvergenceSessions(ctx, storageProvider, secCtx, bundle.Objects.ConvergenceSessions, summary); err != nil {
			return err
		}
		flushKind(projectRoot, objects.KindConvergenceSession, logger)
	}
	return nil
}

func linkCriteriaWithRetry(
	ctx stdcontext.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	criteria []CriteriaTemplate,
	summary *BundleSummary,
) error {
	updateErr := linkCriteriaTemplatesOntoRequirements(ctx, storageProvider, secCtx, criteria, summary)
	if updateErr == nil {
		return nil
	}
	if strings.Contains(updateErr.Error(), "object not found") {
		if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, 15*time.Second); flushErr == nil {
			return linkCriteriaTemplatesOntoRequirements(ctx, storageProvider, secCtx, criteria, summary)
		}
	}
	return updateErr
}

// scenarioSummaryDir returns the directory for a bundle's scenario output: .zqk/scenarios/<sanitized-name>,
// enforcing containment strictly under .zqk/scenarios.
func scenarioSummaryDir(projectRoot, bundleName string) (string, error) {
	if strings.ContainsRune(bundleName, '\x00') {
		return "", errfmt.Errorf("invalid bundle name: contains NUL byte")
	}
	sanitized := strings.TrimSpace(bundleName)
	sanitized = strings.ReplaceAll(sanitized, "/", "-")
	sanitized = strings.ReplaceAll(sanitized, "\\", "-")
	if sanitized == emptyValue {
		sanitized = "default"
	}
	if sanitized == "." || sanitized == ".." {
		return "", errfmt.Errorf("invalid bundle name %q: path traversal not allowed", bundleName)
	}
	scenariosRoot := filepath.Join(projectRoot, paths.ProjectDataDir, "scenarios")
	dir, err := safepath.JoinUnderRoot(scenariosRoot, sanitized)
	if err != nil {
		return "", errfmt.Errorf("invalid scenario summary directory for %q: %w", bundleName, err)
	}
	return dir, nil
}

// LoadScenarioSummary reads .zqk/scenarios/<bundle-name>/scenario-summary.json for a given project root and bundle name.
// Use the same bundle name as in the bundle metadata (e.g. "persistence-traceability-bundle"); the path is derived
// using the same sanitization as emitScenarioSummary.
func LoadScenarioSummary(projectRoot, bundleName string) (*BundleSummary, error) {
	if strings.TrimSpace(projectRoot) == emptyValue || strings.TrimSpace(bundleName) == emptyValue {
		return nil, errfmt.Errorf("projectRoot and bundleName are required")
	}
	dir, err := scenarioSummaryDir(projectRoot, bundleName)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "scenario-summary.json")
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, errfmt.Errorf("read scenario summary %q: %w", path, err)
	}
	var summary BundleSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		return nil, errfmt.Newf("unmarshal scenario summary").Wrap(err)
	}
	return &summary, nil
}

// EmitScenarioSummary writes summary to .zqk/scenarios/<bundle-name>/scenario-summary.json for traceability and debugging.
func EmitScenarioSummary(projectRoot string, summary *BundleSummary) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return errfmt.Errorf("projectRoot is required")
	}
	if summary == nil {
		return errfmt.Errorf("scenario summary is nil")
	}
	dir, err := scenarioSummaryDir(projectRoot, summary.BundleName)
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Errorf("create scenario dir %q: %w", dir, err)
	}
	path := filepath.Join(dir, "scenario-summary.json")
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return errfmt.Newf("marshal scenario summary").Wrap(err)
	}
	if err := fileutil.WriteFileAtomic(path, data, paths.FilePerm600); err != nil {
		return errfmt.Errorf("write %q: %w", path, err)
	}
	return nil
}

func emitScenarioSummary(projectRoot string, summary *BundleSummary) error {
	return EmitScenarioSummary(projectRoot, summary)
}

// executeBundleSteps runs the commands defined in bundle.Steps in order when ApplyMode is ApplyObjectsAndSteps.
// Commands run with projectRoot as their working directory and inherit the current environment, with ZQK_TEST_ROOT
// set to projectRoot so they behave like test-scenarios. Any failing command stops execution and returns an error.
// When stepStdout or stepStderr are non-nil, step command output is streamed there (e.g. CLI stdout/stderr).
func executeBundleSteps(ctx stdcontext.Context, projectRoot string, bundle *Bundle, logger logging.Logger, stepStdout, stepStderr io.Writer) error {
	for i, step := range bundle.Steps {
		if len(step.Commands) == 0 {
			continue
		}
		stepID := step.ID
		if strings.TrimSpace(stepID) == emptyValue {
			stepID = fmt.Sprintf("step-%d", i+1)
		}

		logging.Fluent(logger).Info("ApplyScenarioBundle: executing scenario step").
			String("bundle_name", bundle.Metadata.Name).
			String("step_id", stepID).
			String("description", step.Description).
			Int("command_count", len(step.Commands)).
			Log()

		for _, cmdStr := range step.Commands {
			cmdStr = strings.TrimSpace(cmdStr)
			if cmdStr == emptyValue {
				continue
			}

			logging.Fluent(logger).Info("ApplyScenarioBundle: running step command").
				String("bundle_name", bundle.Metadata.Name).
				String("step_id", stepID).
				String("command", cmdStr).
				Log()

			command := execwrap.CommandContext(ctx, "bash", "-lc", cmdStr)
			command.Dir = projectRoot
			env := os.Environ()
			env = append(env, zqkenv.TestRoot().Name()+"="+projectRoot)
			command.Env = env

			if stepStdout != nil || stepStderr != nil {
				command.Stdout = stepStdout
				command.Stderr = stepStderr
				if command.Stdout == nil {
					command.Stdout = io.Discard
				}
				if command.Stderr == nil {
					command.Stderr = io.Discard
				}
				if err := command.Run(); err != nil {
					exitCode := 0
					if command.ProcessState != nil {
						exitCode = command.ProcessState.ExitCode()
					}
					logging.Fluent(logger).Warn("ApplyScenarioBundle: step command failed").
						String("bundle_name", bundle.Metadata.Name).
						String("step_id", stepID).
						String("command", cmdStr).
						Int("exit_code", exitCode).
						WithError(err).
						Log()
					return errfmt.Errorf("execute scenario step %s command %q: %w", stepID, cmdStr, err)
				}
			} else {
				output, err := command.CombinedOutput()
				exitCode := 0
				if command.ProcessState != nil {
					exitCode = command.ProcessState.ExitCode()
				}
				if err != nil {
					logging.Fluent(logger).Warn("ApplyScenarioBundle: step command failed").
						String("bundle_name", bundle.Metadata.Name).
						String("step_id", stepID).
						String("command", cmdStr).
						Int("exit_code", exitCode).
						String("output", string(output)).
						WithError(err).
						Log()
					return errfmt.Errorf("execute scenario step %s command %q: %w", stepID, cmdStr, err)
				}
				logging.Fluent(logger).Info("ApplyScenarioBundle: step command completed").
					String("bundle_name", bundle.Metadata.Name).
					String("step_id", stepID).
					String("command", cmdStr).
					Int("exit_code", exitCode).
					Log()
			}
		}
	}

	return nil
}

// makeCreatedIDsCacheChecker returns a cache checker that reports "exists" for any ID already created in this apply.
// Used so ref validation accepts goal/criteria/requirement/etc. refs when the referent was created earlier in the same apply.
func makeCreatedIDsCacheChecker(summary *BundleSummary) func(string) (string, bool) {
	return func(id string) (string, bool) {
		if slices.Contains(summary.CreatedGoalIDs, id) ||
			slices.Contains(summary.CreatedCriteriaIDs, id) ||
			slices.Contains(summary.CreatedRequirementIDs, id) ||
			slices.Contains(summary.CreatedTestCaseIDs, id) ||
			slices.Contains(summary.CreatedBacklogItemIDs, id) ||
			slices.Contains(summary.CreatedSchedulerJobIDs, id) ||
			slices.Contains(summary.CreatedDocEntryIDs, id) ||
			slices.Contains(summary.CreatedConvergenceSessionIDs, id) {
			return "", true
		}

		return "", false
	}
}

// bundleTraceabilityKinds returns the list of object kinds that the bundle creates (non-empty sections).
func bundleTraceabilityKinds(bundle *Bundle) []string {
	var kinds []string
	if len(bundle.Objects.Goals) > 0 {
		kinds = append(kinds, objects.KindGoal)
	}
	if len(bundle.Objects.Requirements) > 0 {
		kinds = append(kinds, objects.KindRequirement)
	}
	if len(bundle.Objects.Criteria) > 0 {
		kinds = append(kinds, objects.KindCriteria)
	}
	if len(bundle.Objects.TestCases) > 0 {
		kinds = append(kinds, objects.KindTestCase)
	}
	if len(bundle.Objects.BacklogItems) > 0 {
		kinds = append(kinds, objects.KindBacklogItem)
	}
	if len(bundle.Objects.DocEntries) > 0 {
		kinds = append(kinds, objects.KindDocEntry)
	}
	if len(bundle.Objects.ConvergenceSessions) > 0 {
		kinds = append(kinds, objects.KindConvergenceSession)
	}
	return kinds
}

func applySchedulerJobFixtures(
	ctx stdcontext.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	fixtures []SchedulerJobFixture,
	summary *BundleSummary,
) error {
	for _, fx := range fixtures {
		if fx.Template == nil {
			return errfmt.Errorf("scheduler_job fixture missing template (id_hint=%q id=%q)", fx.IDHint, fx.ID)
		}

		// Determine final ID:
		//   - Prefer explicit ID on fixture.
		//   - Otherwise use id_hint as the ID.
		//   - Otherwise look for an id field in the template.
		finalID := fx.ID
		if finalID == emptyValue {
			if fx.IDHint != emptyValue {
				finalID = fx.IDHint
			} else if rawID := objects.GetString(fx.Template, objects.FieldKeyID); rawID != emptyValue {
				finalID = rawID
			}
		}
		if finalID == emptyValue {
			return errfmt.Errorf("scheduler_job fixture must specify id, id_hint, or template.id")
		}

		// Copy template so we do not mutate the original map from the bundle.
		allocCap := len(fx.Template)
		if allocCap <= math.MaxInt-2 {
			allocCap += 2
		}
		obj := make(map[string]any, allocCap)
		for k, v := range fx.Template {
			obj[k] = v
		}
		obj[objects.FieldKeyID] = finalID
		if _, ok := obj[objects.FieldKeyKind]; !ok {
			obj[objects.FieldKeyKind] = objects.KindSchedulerJob
		}

		if err := storageProvider.Create(ctx, secCtx, obj); err != nil {
			return errfmt.Errorf("create scheduler_job %q from fixture (id_hint=%q): %w", finalID, fx.IDHint, err)
		}

		summary.CreatedSchedulerJobIDs = append(summary.CreatedSchedulerJobIDs, finalID)
		if fx.IDHint != emptyValue {
			summary.HintToID[fx.IDHint] = finalID
		}
	}
	return nil
}

func flushKind(projectRoot string, kind string, logger logging.Logger) {
	if flushErr := caspkg.FlushKindListingIndexForProjectRootWithTimeout(projectRoot, kind, 15*time.Second); flushErr != nil {
		logging.Fluent(logger).Warn("CAS flush after " + kind + " failed").
			WithError(flushErr).
			Log()
	}
}
