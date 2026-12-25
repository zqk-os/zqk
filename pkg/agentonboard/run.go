package agentonboard

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specialization"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// SeatFunc seeds default agent seating; injected so CLI can call system.SeedDefaultAgentSeatingPack
// without an import cycle (system → agentonboard).
type SeatFunc func(projectRoot string, logger logging.Logger) (created int, err error)

// BuiltinSyncResult summarizes built-in policy, prompt_template, and scheduler_job
// synchronization performed during agent-onboard (reusing `zqk sync all` backfill logic).
type BuiltinSyncResult struct {
	PoliciesBackfilled []string `json:"policies_backfilled,omitempty" yaml:"policies_backfilled,omitempty"`
	PoliciesMissing    []string `json:"policies_missing,omitempty" yaml:"policies_missing,omitempty"`
	PromptsBackfilled  []string `json:"prompts_backfilled,omitempty" yaml:"prompts_backfilled,omitempty"`
	PromptsMissing     []string `json:"prompts_missing,omitempty" yaml:"prompts_missing,omitempty"`
	JobsUpdated        []string `json:"jobs_updated,omitempty" yaml:"jobs_updated,omitempty"`
	JobsOutdated       []string `json:"jobs_outdated,omitempty" yaml:"jobs_outdated,omitempty"`
}

// BuiltinSyncFunc synchronizes missing built-in policies, prompt templates, and stale
// built-in scheduler jobs; injected so CLI can wire system.SyncSeededPoliciesAndPrompts
// and system.SyncSeededSchedulerJobs without an import cycle (system → agentonboard).
type BuiltinSyncFunc func(projectRoot string, dryRun bool) (*BuiltinSyncResult, error)

// Options configures a Vector A/B onboard run.
type Options struct {
	ProjectRoot   string
	Logger        logging.Logger
	Seat          SeatFunc
	SyncBuiltins  BuiltinSyncFunc
	DryRun        bool
	DetectOnly    bool
	SkipSeat      bool
	SkipPrime     bool
	SkipSpecsSync bool
	AllVendors    bool
	Headless      bool                  // force Vector B: prime AGENTS.md only (unless AllVendors)
	Force         bool                  // overwrite existing vendor directive files
	VendorFilter  map[VendorID]struct{} // nil = no filter
	SessionOK     bool                  // soft auth signal from caller
}

// StageResult is one fail-closed stage outcome.
type StageResult struct {
	Status string         `json:"status"` // ok | warn | skipped | failed
	Detail map[string]any `json:"detail,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// Result is the structured onboard outcome (FormatOutput payload).
type Result struct {
	Schema             string                     `json:"schema"`
	Status             string                     `json:"status"` // success | blocked | failed
	Vector             string                     `json:"vector"`
	Stages             map[string]StageResult     `json:"stages"`
	NextSteps          []string                   `json:"next_steps"`
	SyncReport         string                     `json:"sync_report,omitempty"`
	EdgeSignals        []EdgeSignal               `json:"edge_signals,omitempty"`
	MarketProbeOpen    []MarketProbeQuestion      `json:"market_probe_open,omitempty"`
	SpecializationTier string                     `json:"specialization_tier,omitempty"`
	PackPaths          []string                   `json:"pack_paths,omitempty"`
	SpecsSync          *bootstrap.SyncSpecsResult `json:"specs_sync,omitempty"`
	BuiltinsSync       *BuiltinSyncResult         `json:"builtins_sync,omitempty"`
	SkillsSync         *SkillSyncResult           `json:"skills_sync,omitempty"`
	AgentsExported     []string                   `json:"agents_exported,omitempty"`
	Warnings           []string                   `json:"warnings,omitempty"`
}

// Run executes detect → (auth warn) → seat → prime → kernel sync → smoke.
func Run(opts Options) (*Result, error) {
	root := opts.ProjectRoot
	if root == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	if _, err := fileutil.Stat(root); err != nil {
		return nil, errfmt.Newf("project root").Wrap(err)
	}

	res := &Result{
		Schema: ResultSchema,
		Stages: map[string]StageResult{},
	}

	detected, edge := runDetectAndAuthStages(root, opts, res)
	if opts.DetectOnly {
		return applyDetectOnlyStages(res), nil
	}

	runSpecsAndBuiltinsSync(root, opts, res)

	seatingCreated, seatOK := runSeatingStage(root, opts, res)
	if !seatOK {
		return res, nil
	}

	primed, skipped, packPaths, primeOK := runPrimeWorkspaceStage(root, opts, res, detected)
	if !primeOK {
		return res, nil
	}

	if !runKernelSyncAndSmokeStages(root, opts, res, detected, edge, seatingCreated, primed, skipped, packPaths) {
		return res, nil
	}

	if opts.Logger != nil {
		logging.Fluent(opts.Logger).Info("agent-onboard finished").
			String("status", res.Status).
			String("vector", res.Vector).
			Log()
	}

	res.NextSteps = nextSteps(res)
	return res, nil
}

func runDetectAndAuthStages(root string, opts Options, res *Result) ([]DetectedVendor, []EdgeSignal) {
	detected := DetectVendors(root)
	edge := CollectEdgeSignals(root)
	res.EdgeSignals = edge
	res.SpecializationTier = string(specialization.GetCurrentTier())
	res.Vector = InferVector(detected)
	if opts.Headless {
		res.Vector = "B"
	}
	res.Stages[StageDetect] = StageResult{
		Status: StageOK,
		Detail: map[string]any{
			"detected":            detected,
			"count":               len(detected),
			"edge_signals":        edge,
			"headless_requested":  opts.Headless,
			"strong_edge_signals": AnyStrongEdgeSignal(edge),
		},
	}
	if res.Vector == "B" {
		res.MarketProbeOpen = MarketProbeChecklist()
	}

	authStatus := StageOK
	authDetail := map[string]any{"session_ok": opts.SessionOK}
	if !opts.SessionOK {
		if zqkenv.IsCommunityEdition {
			authStatus = StageOK
			authDetail[objects.FieldKeyNote] = "Community edition local session active"
		} else {
			authStatus = StageWarn
			authDetail[objects.FieldKeyNote] = "No active session observed; seating/object mutate may fail until auth login"
		}
	}
	res.Stages[StageAuth] = StageResult{Status: authStatus, Detail: authDetail}
	return detected, edge
}

func applyDetectOnlyStages(res *Result) *Result {
	res.Status = ResultSuccess
	res.Stages[StageSeat] = StageResult{Status: StageSkipped}
	res.Stages[StagePrimeWorkspace] = StageResult{Status: StageSkipped}
	res.Stages[StagePrimeKernel] = StageResult{Status: StageSkipped}
	res.Stages[StageSmoke] = StageResult{Status: StageSkipped}
	res.NextSteps = []string{
		"Re-run without --detect-only to seat, prime workspace directives, and write sync report",
		"docs/onboarding/COMMUNITY_FIRST_RUN.md",
		"docs/onboarding/EDGE_HEADLESS_FIRST_RUN.md",
	}
	return res
}

func runSpecsAndBuiltinsSync(root string, opts Options, res *Result) {
	// Automatically refresh stale project-local built-in specs from the embedded
	// bootstrap archive when .zqk/specs or .zqk/process exists (upgraded projects, e.g. #1431, #1486).
	specsDir := filepath.Join(root, paths.ProcessInternalDir)
	processDir := filepath.Join(root, paths.ProcessDir)
	specsInfo, specsStatErr := fileutil.Stat(specsDir)
	processInfo, processStatErr := fileutil.Stat(processDir)
	hasSpecsDir := specsStatErr == nil && specsInfo.IsDir()
	hasProcessDir := processStatErr == nil && processInfo.IsDir()
	if opts.SkipSpecsSync {
		res.Stages[StageSpecsSync] = StageResult{
			Status: StageSkipped,
			Detail: map[string]any{
				"reason": "--skip-specs-sync was set; built-in spec files and built-in policy, prompt template, and scheduler job backfill were left unchanged",
				"flag":   "--skip-specs-sync",
			},
		}
	} else if hasSpecsDir || hasProcessDir {
		specSyncRes, specErr := bootstrap.SyncBuiltinSpecs(root, bootstrap.SyncSpecsOptions{DryRun: opts.DryRun})
		if specErr != nil {
			res.Warnings = append(res.Warnings, "failed to sync built-in specs: "+specErr.Error())
		} else {
			res.SpecsSync = specSyncRes
			res.Stages[StageSpecsSync] = specsSyncStage(specSyncRes, opts.DryRun)
		}
	}

	// Automatically backfill missing built-in policies, prompt templates, and stale
	// built-in scheduler jobs on upgraded projects using the exact same logic as `zqk sync all` (#1486).
	if opts.SyncBuiltins != nil && !opts.SkipSpecsSync {
		builtinsRes, builtinsErr := opts.SyncBuiltins(root, opts.DryRun)
		if builtinsErr != nil {
			res.Warnings = append(res.Warnings, "failed to sync built-in kernel objects: "+builtinsErr.Error())
		} else if builtinsRes != nil {
			res.BuiltinsSync = builtinsRes
		}
	}
}

func runSeatingStage(root string, opts Options, res *Result) (int, bool) {
	if opts.SkipSeat {
		res.Stages[StageSeat] = StageResult{Status: StageSkipped}
		return 0, true
	}
	if opts.Seat == nil {
		res.Stages[StageSeat] = StageResult{
			Status: StageFailed,
			Error:  "seating function not configured",
		}
		res.Status = ResultBlocked
		res.NextSteps = []string{"Internal error: seat func missing; report to maintainers"}
		return 0, false
	}
	if opts.DryRun {
		res.Stages[StageSeat] = StageResult{
			Status: StageOK,
			Detail: map[string]any{"dry_run": true, objects.FieldKeyNote: "would seed default seating if missing"},
		}
		return 0, true
	}
	created, err := opts.Seat(root, opts.Logger)
	if err != nil {
		res.Stages[StageSeat] = StageResult{Status: StageFailed, Error: err.Error()}
		res.Status = ResultBlocked
		exe := brand.ExecutableName()
		res.NextSteps = []string{
			"Fix seating errors, then re-run: " + exe + " system agent-onboard --apply",
			"Or repair: " + exe + " system seed-default-agent-seating",
		}
		logging.LogSwallowedError(err)
		return 0, false
	}
	res.Stages[StageSeat] = StageResult{
		Status: StageOK,
		Detail: map[string]any{"created": created},
	}
	return created, true
}

func selectVendorsForOnboard(opts Options, detected []DetectedVendor, vector string) []Vendor {
	if len(opts.VendorFilter) > 0 {
		// Explicit --vendors selection primes the requested known vendors even if
		// their workspace markers do not exist yet (#1306).
		return ensureAgentsMD(FilterVendors(KnownVendors(), opts.VendorFilter))
	}
	vendors := ensureAgentsMD(VendorsToPrime(detected, opts.AllVendors))
	if (opts.Headless || vector == "B") && !opts.AllVendors {
		return headlessVendorsOnly(vendors)
	}
	return vendors
}

func runPrimeWorkspaceStage(root string, opts Options, res *Result, detected []DetectedVendor) ([]string, []string, []string, bool) {
	if opts.SkipPrime {
		res.Stages[StagePrimeWorkspace] = StageResult{Status: StageSkipped}
		return nil, nil, nil, true
	}

	vendors := selectVendorsForOnboard(opts, detected, res.Vector)
	wr, err := WriteVendorConfigs(root, vendors, opts.DryRun, opts.Force)
	if err != nil {
		stageErr := err.Error()
		if len(wr.Failed) > 0 {
			stageErr = strings.Join(wr.Failed, "; ")
		}
		res.Stages[StagePrimeWorkspace] = StageResult{
			Status: StageFailed,
			Error:  stageErr,
			Detail: map[string]any{"write_failures": wr.Failed},
		}
		res.Status = ResultBlocked
		res.NextSteps = []string{hostIntegrationRecoveryStep(stageErr)}
		return nil, nil, nil, false
	}

	primed, skipped := wr.Written, wr.Skipped
	overwritten := append([]string(nil), wr.Overwritten...)
	backups := append([]string(nil), wr.Backups...)
	if len(wr.Warnings) > 0 {
		res.Warnings = append(res.Warnings, wr.Warnings...)
	}

	packPaths, err := WriteVendorPacks(root, vendors, opts.DryRun, opts.Force)
	if err != nil {
		res.Stages[StagePrimeWorkspace] = StageResult{Status: StageFailed, Error: err.Error()}
		res.Status = ResultBlocked
		res.NextSteps = []string{"Fix .zqk/agent_packs write errors, then re-run agent-onboard"}
		logging.LogSwallowedError(err)
		return nil, nil, nil, false
	}
	res.PackPaths = packPaths

	skillRes, skillsOK := syncWorkspaceSkillsForOnboard(root, opts, res, detected, vendors)
	if !skillsOK {
		return nil, nil, nil, false
	}

	var agentsExported []string
	if hasVendorID(vendors, VendorClaudeCode) {
		agentRes, exportOK := exportClaudeAgentsForOnboard(root, opts, res)
		if !exportOK {
			return nil, nil, nil, false
		}
		if agentRes != nil {
			agentsExported = agentRes.Written
			primed = append(primed, agentRes.Written...)
			overwritten = append(overwritten, agentRes.Overwritten...)
			backups = append(backups, agentRes.Backups...)
			skipped = append(skipped, agentRes.Skipped...)
			if len(agentRes.Warnings) > 0 {
				res.Warnings = append(res.Warnings, agentRes.Warnings...)
			}
		}
	}
	res.AgentsExported = agentsExported

	res.Stages[StagePrimeWorkspace] = StageResult{
		Status: StageOK,
		Detail: buildPrimeStageDetail(root, opts, vendors, primed, skipped, overwritten, backups, packPaths, skillRes, agentsExported, res.Warnings),
	}
	return primed, skipped, packPaths, true
}

func syncWorkspaceSkillsForOnboard(root string, opts Options, res *Result, detected []DetectedVendor, vendors []Vendor) (*SkillSyncResult, bool) {
	matRes, matErr := MaterializeKernelSkills(context.Background(), MaterializeSkillsOptions{
		ProjectRoot: root,
		DryRun:      opts.DryRun,
		Force:       opts.Force,
	})
	if matErr != nil {
		res.Stages[StagePrimeWorkspace] = StageResult{Status: StageFailed, Error: matErr.Error()}
		res.Status = ResultBlocked
		res.NextSteps = []string{"Fix .zqk/skills materialization errors, then re-run agent-onboard"}
		logging.LogSwallowedError(matErr)
		return nil, false
	}

	skillDetected := detected
	if len(opts.VendorFilter) > 0 {
		for _, v := range vendors {
			if !hasVendor(skillDetected, v.ID) {
				skillDetected = append(skillDetected, DetectedVendor{ID: v.ID, DisplayName: v.DisplayName})
			}
		}
	}
	skillRes, err := SyncSkills(root, skillDetected, opts.AllVendors, opts.Headless && len(opts.VendorFilter) == 0, opts.DryRun, opts.Force)
	if err != nil {
		res.Stages[StagePrimeWorkspace] = StageResult{Status: StageFailed, Error: err.Error()}
		res.Status = ResultBlocked
		res.NextSteps = []string{"Fix skill sync errors, then re-run agent-onboard"}
		logging.LogSwallowedError(err)
		return nil, false
	}
	if matRes != nil {
		skillRes.Materialized = matRes.Written
	}
	res.SkillsSync = skillRes
	return skillRes, true
}

func exportClaudeAgentsForOnboard(root string, opts Options, res *Result) (*ExportAgentsResult, bool) {
	agentRes, exportErr := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		DryRun:      opts.DryRun,
		Force:       opts.Force,
	})
	if exportErr == nil {
		return agentRes, true
	}
	stageErr := exportErr.Error()
	var writeFailures []string
	if agentRes != nil && len(agentRes.Failed) > 0 {
		writeFailures = agentRes.Failed
		stageErr = strings.Join(agentRes.Failed, "; ")
	}
	res.Stages[StagePrimeWorkspace] = StageResult{
		Status: StageFailed,
		Error:  stageErr,
		Detail: map[string]any{"write_failures": writeFailures},
	}
	res.Status = ResultBlocked
	res.NextSteps = []string{hostIntegrationRecoveryStep(stageErr)}
	return nil, false
}

func buildPrimeStageDetail(
	root string,
	opts Options,
	vendors []Vendor,
	primed, skipped, overwritten, backups, packPaths []string,
	skillRes *SkillSyncResult,
	agentsExported, warnings []string,
) map[string]any {
	var fileActions []map[string]string
	for _, f := range primed {
		action := "synced"
		if opts.DryRun {
			if fileutil.Exists(filepath.Join(root, f)) {
				action = "would_overwrite"
			} else {
				action = "would_create"
			}
		}
		fileActions = append(fileActions, map[string]string{"path": f, "action": action})
	}
	for _, f := range skipped {
		fileActions = append(fileActions, map[string]string{"path": f, "action": "unchanged"})
	}

	primeDetail := map[string]any{
		"files":                 primed,
		"file_actions":          fileActions,
		"overwritten":           overwritten,
		"backups":               backups,
		objects.FieldKeySkipped: skipped,
		"pack_paths":            packPaths,
		"skills_materialized":   skillRes.Materialized,
		"skills_linked":         skillRes.Linked,
		"skills_pruned":         skillRes.Pruned,
		"skills_skipped":        skillRes.Skipped,
		"agents_exported":       agentsExported,
		"dry_run":               opts.DryRun,
		"force":                 opts.Force,
		"vendors":               vendorIDs(vendors),
	}
	if len(warnings) > 0 {
		primeDetail["warnings"] = warnings
	}
	return primeDetail
}

func runKernelSyncAndSmokeStages(
	root string,
	opts Options,
	res *Result,
	detected []DetectedVendor,
	edge []EdgeSignal,
	seatingCreated int,
	primed, skipped, packPaths []string,
) bool {
	smokeOK, smokeDetail := smoke(root, opts.DryRun, opts.SkipPrime, primed, skipped)
	fp := WorkspaceFingerprint(root, res.Vector, detected)
	var skillsLinked, skillsPruned []string
	if res.SkillsSync != nil {
		skillsLinked = res.SkillsSync.Linked
		skillsPruned = res.SkillsSync.Pruned
	}
	report := SyncReport{
		Schema:         SyncReportSchema,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
		Vector:         res.Vector,
		Detected:       detected,
		PrimedFiles:    primed,
		SkippedFiles:   skipped,
		PackPaths:      packPaths,
		SkillsLinked:   skillsLinked,
		SkillsPruned:   skillsPruned,
		Fingerprint:    fp,
		EdgeSignals:    edge,
		SeatingCreated: seatingCreated,
		SmokeOK:        smokeOK,
		// promote lite sync (+ fingerprint) to CAS object when multi-workspace needs graph identity
		Notes: []string{"workspace→kernel lite registration; packs under .zqk/agent_packs/; seating objects live in CAS"},
	}

	rel, err := WriteSyncReport(root, report, opts.DryRun)
	if err != nil {
		res.Stages[StagePrimeKernel] = StageResult{Status: StageFailed, Error: err.Error()}
		res.Status = ResultBlocked
		res.NextSteps = []string{"Fix .zqk/agent-runtime write permissions, then re-run"}
		logging.LogSwallowedError(err)
		return false
	}
	res.SyncReport = rel
	res.Stages[StagePrimeKernel] = StageResult{
		Status: StageOK,
		Detail: map[string]any{objects.FieldKeyPath: rel, "dry_run": opts.DryRun, "fingerprint": fp},
	}

	if smokeOK {
		res.Stages[StageSmoke] = StageResult{Status: StageOK, Detail: smokeDetail}
		res.Status = ResultSuccess
	} else {
		res.Stages[StageSmoke] = StageResult{Status: StageFailed, Detail: smokeDetail}
		res.Status = ResultFailed
	}
	return true
}

func ensureAgentsMD(vendors []Vendor) []Vendor {
	for _, v := range vendors {
		if v.ID == VendorAgentsMD {
			return vendors
		}
	}
	for _, v := range KnownVendors() {
		if v.ID == VendorAgentsMD {
			return append([]Vendor{v}, vendors...)
		}
	}
	return vendors
}

func vendorIDs(vendors []Vendor) []string {
	ids := make([]string, 0, len(vendors))
	for _, v := range vendors {
		ids = append(ids, string(v.ID))
	}
	return ids
}

func headlessVendorsOnly(vendors []Vendor) []Vendor {
	var out []Vendor
	for _, v := range vendors {
		if v.ID == VendorAgentsMD {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		for _, v := range KnownVendors() {
			if v.ID == VendorAgentsMD {
				return []Vendor{v}
			}
		}
	}
	return out
}

func smoke(projectRoot string, dryRun, skipPrime bool, primed, skipped []string) (ok bool, detail map[string]any) {
	detail = map[string]any{}
	checks := map[string]bool{}

	if dryRun {
		checks["sync_report_would_exist"] = true
		if !skipPrime {
			checks["directive_would_exist"] = len(primed)+len(skipped) > 0
		}
		detail["checks"] = checks
		detail["dry_run"] = true
		return true, detail
	}

	if !skipPrime {
		agentsMD := filepath.Join(projectRoot, ".agents", "AGENTS.md")
		okDirective := pathExists(agentsMD) || len(primed) > 0 || len(skipped) > 0
		checks["directive"] = okDirective
		detail["checks"] = checks
		detail[objects.FieldKeyNote] = "Smoke verifies regenerable directives; sync report write is gated after smoke"
		return okDirective, detail
	}
	detail["checks"] = checks
	detail[objects.FieldKeyNote] = "prime skipped; seating verified at seat stage"
	return true, detail
}

func nextSteps(res *Result) []string {
	exe := brand.ExecutableName()
	steps := []string{
		exe + " workflow whats-next --format json",
	}
	if res.Vector == "B" {
		steps = append(steps,
			"docs/onboarding/EDGE_HEADLESS_FIRST_RUN.md",
			"docs/strategy/open-core/SKU_ONBOARDING_SURFACES.md",
		)
	} else {
		steps = append(steps,
			"docs/onboarding/COMMUNITY_FIRST_RUN.md",
			"Connect MCP: "+exe+" mcp serve (see start-here)",
		)
	}
	if res.Status != ResultSuccess {
		steps = append([]string{"Re-run: " + exe + " system agent-onboard --apply"}, steps...)
	}
	return steps
}
