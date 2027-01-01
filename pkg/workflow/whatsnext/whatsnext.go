package whatsnext

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tpm"
)

// Default starter community spine identifiers (repo lane); still resolved only until user strategy exists.
const (
	defaultAlphaPriorityPlanID = "PRI-STARTER-COMMUNITY-001"
	starterVisionID            = "VIS-STARTER-COMMUNITY-001"
	starterGoalID              = "GOAL-STARTER-COMMUNITY-001"
)

// StrategicObjectLister is the minimal listing interface required to detect user strategic objects.
type StrategicObjectLister interface {
	List(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// IsStarterOnboardingPlanID reports whether id is the default community starter priority plan.
func IsStarterOnboardingPlanID(id string) bool {
	return strings.TrimSpace(id) == defaultAlphaPriorityPlanID
}

func resolveWhatsNextSecurityContext(ctx context.Context) *pkgctx.SecurityContext {
	if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil {
		return secCtx
	}
	return pkgctx.NewSystemSecurityContext()
}

// HasNonStarterStrategicObjects returns true if storage contains any non-archived
// user Vision, Goal, PriorityPlan, or StrategicPlan outside the starter spine.
func HasNonStarterStrategicObjects(ctx context.Context, sp StrategicObjectLister) bool {
	if sp == nil {
		return false
	}
	secCtx := resolveWhatsNextSecurityContext(ctx)
	storageCtx := pkgctx.GetStorageContext()

	checks := []struct {
		kind      string
		starterID string
	}{
		{kind: objects.KindVision, starterID: starterVisionID},
		{kind: objects.KindGoal, starterID: starterGoalID},
		{kind: objects.KindPriorityPlan, starterID: defaultAlphaPriorityPlanID},
		{kind: objects.KindStrategicPlan, starterID: ""},
	}
	for _, chk := range checks {
		res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			NotArchived(chk.kind).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus).
			Build())
		if err != nil || res == nil {
			continue
		}
		for _, obj := range res.Objects {
			id := koi.ID(obj)
			if id == "" || (chk.starterID != "" && id == chk.starterID) {
				continue
			}
			if koi.IsArchive(obj) || koi.IsStatus(obj, objects.ObjectStatusArchived) || koi.IsStatus(obj, "cancelled") {
				continue
			}
			return true
		}
	}
	return false
}

const WhatsNextSchema = "zqk_whats_next_v1"

const measureSubprocessTimeout = 120 * time.Second

// whatsNextOut is the zqk_whats_next_v1 composite document.
type WhatsNextOut struct {
	Schema                    string                  `json:"schema"`
	PriorityPlan              *WhatsNextPriorityPlan  `json:"priority_plan"`
	ActivePlans               []WhatsNextPriorityPlan `json:"active_plans,omitempty"`
	BacklogCountsByStatus     map[string]int          `json:"backlog_counts_by_status"`
	ConvergenceSessionsActive []WhatsNextCVSRow       `json:"convergence_sessions_active"`
	MeasureSessionID          *string                 `json:"measure_session_id"`
	MeasureCompressed         map[string]any          `json:"measure_compressed,omitempty"`
	MeasureSkipReason         string                  `json:"measure_skip_reason,omitempty"`
	MeasureError              string                  `json:"measure_error,omitempty"`
	AgentInstruction          string                  `json:"agent_instruction,omitempty"`
	// PackagingCue is a PRI≈PR wrap hint when the selected plan has no open children.
	PackagingCue string   `json:"packaging_cue,omitempty"`
	ObserverTips []string `json:"observer_tips,omitempty"`
	// KernelAmbience is the TPM thought projector (cached system check + live drafts).
	KernelAmbience *KernelAmbience `json:"kernel_ambience,omitempty"`
	// FillItem is one kernel job when the lead has no live ATK. Do not remint orch.
	FillItem *FillItem `json:"fill_item,omitempty"`
	// StrategicReplenishmentCue informs the agent/TPM when the execution runway <= 1.
	StrategicReplenishmentCue string `json:"strategic_replenishment_cue,omitempty"`
	RunwayDepth               int    `json:"runway_depth,omitempty"`
	// MaterializedViewStale indicates whether the fast projection is currently recovering from disruption.
	MaterializedViewStale bool `json:"materialized_view_stale,omitempty"`
	// MaterializedViewRecovering indicates whether an asynchronous background rebuild is in progress.
	MaterializedViewRecovering bool `json:"materialized_view_recovering,omitempty"`
	// MaterializedViewDegradedReason explains the disruption condition (e.g. staleness or cold boot).
	MaterializedViewDegradedReason string `json:"materialized_view_degraded_reason,omitempty"`
	// PipelineFeedback captures build/CI pipeline execution telemetry and status.
	PipelineFeedback *PipelineTelemetrySummary `json:"pipeline_feedback,omitempty"`
	// PipelineConvergenceCue recommends actions when build or CI failures block convergence.
	PipelineConvergenceCue string `json:"pipeline_convergence_cue,omitempty"`
	// SearchCompliance surfaces rolling zgrep vs. raw grep/find ROI telemetry and steering cues.
	SearchCompliance *interceptor.ComplianceSteeringSignal `json:"search_compliance,omitempty"`
	// LLMSpend surfaces rolling-window LLM token and cost telemetry from the usage ledger.
	LLMSpend *LLMSpendSummary `json:"llm_spend,omitempty" yaml:"llm_spend,omitempty"`
	// StreamAdvisories surfaces active non-policy-covered recommendations from zqk-stream-interpreter.
	StreamAdvisories []observerpkg.StreamRecommendation `json:"stream_advisories,omitempty" yaml:"stream_advisories,omitempty"`
	// SignedDelegations surfaces operator-signed delegation grants applicable to the querying seat/persona.
	SignedDelegations []WhatsNextDelegation `json:"signed_delegations,omitempty" yaml:"signed_delegations,omitempty"`
	// SampleReachability surfaces sample-target deadline reachability signals for metrics and criteria.
	SampleReachability []SampleReachabilitySignal `json:"sample_reachability,omitempty" yaml:"sample_reachability,omitempty"`
	// StandingDecisions lists active, non-expired, non-revoked decisions applicable to this seat.
	StandingDecisions []decisioninbox.StandingDecision `json:"standing_decisions,omitempty" yaml:"standing_decisions,omitempty"`
	// Delegations lists active standing delegations applicable to this seat.
	Delegations []decisioninbox.StandingDecision `json:"delegations,omitempty" yaml:"delegations,omitempty"`
	// OpenQuestionsCount surfaces the number of unanswered questions in the decision inbox.
	OpenQuestionsCount int `json:"open_questions_count,omitempty" yaml:"open_questions_count,omitempty"`
}

type WhatsNextPriorityPlan struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type WhatsNextCVSRow struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	CurrentPhase string `json:"current_phase"`
	Status       string `json:"status"`
}

// NewWhatsNextCmd returns workflow whats-next command.

func getObserverTips() []string {
	return observerpkg.ReadCachedTips(zqkenv.ProjectRoot().Get())
}

// EvaluateSearchCompliance evaluates rolling 24h zgrep compliance telemetry for projectRoot.
func EvaluateSearchCompliance(projectRoot string) *interceptor.ComplianceSteeringSignal {
	return interceptor.EvaluateComplianceSteering(
		projectRoot,
		interceptor.DefaultComplianceSteeringWindow,
		interceptor.DefaultComplianceSteeringMinPct,
	)
}

func resolvePriorityPlanForWhatsNext(ctx context.Context, sp storage.ObjectStorageProvider, explicit string, personaIDs []string) (planID string, summ *WhatsNextPriorityPlan, activePlans []WhatsNextPriorityPlan) {
	// 1. Explicit plan request always wins — no work check needed.
	if explicit != emptyValue {
		if pID, pSumm, ok := resolveExplicitWhatsNextPlan(ctx, sp, explicit, personaIDs); ok {
			return pID, pSumm, nil
		}
	}

	// 2. Collect all candidate plans (operational + strategic).
	candidates, hasNonStarter := collectWhatsNextPlanCandidates(ctx, sp, explicit, personaIDs)

	// 3. Fallback to the hardcoded default starter plan only when no real plans or user strategic objects exist
	// (preserving paused-starter resolution on fresh greenfield projects).
	if len(candidates) == 0 {
		if !hasNonStarter {
			pID, pSumm := fallbackStarterPlan(ctx, sp, personaIDs)
			return pID, pSumm, nil
		}
		return "", nil, nil
	}

	candidates = preferSeatedPlansWithOpenWork(ctx, sp, candidates, personaIDs)

	// 4. Score candidates: prefer shovel-ready execution plans over grooming megas.
	return scoreAndSelectWhatsNextPlan(ctx, sp, candidates, personaIDs)
}

// PlanReader is the minimal storage surface required to resolve an explicit plan object.
type PlanReader interface {
	Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// FindExplicitPlanObject looks up an explicit priority_plan or strategic_plan by ID
// matching personaIDs, checking direct Read before falling back to ById queries.
func FindExplicitPlanObject(ctx context.Context, sp PlanReader, secCtx *pkgctx.SecurityContext, explicit string, personaIDs []string) (map[string]any, bool) {
	if obj, err := sp.Read(ctx, secCtx, explicit); err == nil && obj != nil && hasPersonaMatch(obj, personaIDs) {
		return obj, true
	}
	storageCtx := pkgctx.GetStorageContext()
	fields := []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs}
	res, lerr := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ById(objects.KindPriorityPlan, explicit).
		Limit(1).
		IncludeFields(fields...).
		Build())
	if lerr != nil || len(res.Objects) == 0 {
		res, lerr = sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			ById(objects.KindStrategicPlan, explicit).
			Limit(1).
			IncludeFields(fields...).
			Build())
	}
	if lerr == nil && len(res.Objects) > 0 && hasPersonaMatch(res.Objects[0], personaIDs) {
		return res.Objects[0], true
	}
	return nil, false
}

func resolveExplicitWhatsNextPlan(ctx context.Context, sp storage.ObjectStorageProvider, explicit string, personaIDs []string) (string, *WhatsNextPriorityPlan, bool) {
	obj, ok := FindExplicitPlanObject(ctx, sp, pkgctx.NewSystemSecurityContext(), explicit, personaIDs)
	if !ok {
		return "", nil, false
	}
	pID, pSumm := summarizePriorityPlan(obj)
	return pID, pSumm, true
}

func collectWhatsNextPlanCandidates(ctx context.Context, sp storage.ObjectStorageProvider, explicit string, personaIDs []string) ([]map[string]any, bool) {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	// Shared with CLI whats-next so grooming next-columns appear in ambient.
	// TRACK: follow-up in kernel backlog
	planStatuses := objects.PlanWhatsNextCandidateStatuses()
	var candidates []map[string]any
	for _, st := range planStatuses {
		for _, kind := range []string{objects.KindPriorityPlan, objects.KindStrategicPlan} {
			res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
				ByStatus(kind, st).
				IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
				Build())
			if err == nil {
				for _, obj := range res.Objects {
					if hasPersonaMatch(obj, personaIDs) {
						candidates = append(candidates, obj)
					}
				}
			}
		}
	}

	hasNonStarter := explicit != defaultAlphaPriorityPlanID && HasNonStarterStrategicObjects(ctx, sp)
	candidates, hasNonStarter = filterStarterPlanCandidates(candidates, explicit, hasNonStarter)

	// Also try a broad list in case status filtering missed some
	if len(candidates) == 0 {
		for _, kind := range []string{objects.KindPriorityPlan, objects.KindStrategicPlan} {
			res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
				ActiveNotComplete(kind).
				IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
				Build())
			if err == nil {
				for _, obj := range res.Objects {
					st, _ := obj[objects.FieldKeyStatus].(string)
					if planStatusEligible(st) && hasPersonaMatch(obj, personaIDs) {
						candidates = append(candidates, obj)
					}
				}
			}
		}
		candidates, hasNonStarter = filterStarterPlanCandidates(candidates, explicit, hasNonStarter)
	}

	filtered := candidates[:0]
	for _, obj := range candidates {
		if planStatusEligible(koi.Status(obj)) {
			filtered = append(filtered, obj)
		}
	}
	return filterStarterPlanCandidates(filtered, explicit, hasNonStarter)
}

func filterStarterPlanCandidates(items []map[string]any, explicit string, hasNonStarter bool) ([]map[string]any, bool) {
	if explicit == defaultAlphaPriorityPlanID {
		return items, hasNonStarter
	}
	if !hasNonStarter {
		for _, obj := range items {
			if koi.ID(obj) != defaultAlphaPriorityPlanID {
				hasNonStarter = true
				break
			}
		}
	}
	if !hasNonStarter {
		return items, false
	}
	realOnly := make([]map[string]any, 0, len(items))
	for _, obj := range items {
		if koi.ID(obj) != defaultAlphaPriorityPlanID {
			realOnly = append(realOnly, obj)
		}
	}
	return realOnly, true
}

func fallbackStarterPlan(ctx context.Context, sp storage.ObjectStorageProvider, personaIDs []string) (string, *WhatsNextPriorityPlan) {
	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := sp.Read(ctx, secCtx, defaultAlphaPriorityPlanID)
	if err != nil || obj == nil || !hasPersonaMatch(obj, personaIDs) {
		return "", nil
	}
	if koi.IsStatus(obj, objects.ObjectStatusComplete) || koi.IsStatus(obj, objects.ObjectStatusArchived) {
		return "", nil
	}
	if !planHasWork(ctx, sp, defaultAlphaPriorityPlanID) {
		return "", nil
	}
	return summarizePriorityPlan(obj)
}

func scoreAndSelectWhatsNextPlan(ctx context.Context, sp storage.ObjectStorageProvider, candidates []map[string]any, personaIDs []string) (string, *WhatsNextPriorityPlan, []WhatsNextPriorityPlan) {
	// When any in_progress/active plan has open (non-terminal) BLIs, do not let
	// grooming/prioritizing umbrella plans win solely on historical link count.
	executionReady := false
	for _, obj := range candidates {
		id := koi.ID(obj)
		if id == emptyValue {
			continue
		}
		st := koi.Status(obj)
		if planStatusExecutionReady(st) && countOpenLinkedBLIs(ctx, sp, id, personaIDs) > 0 {
			executionReady = true
			break
		}
	}

	var (
		bestPlan    map[string]any
		activePlans []WhatsNextPriorityPlan
	)
	bestScore := -1

	for _, obj := range candidates {
		id := koi.ID(obj)
		if id == emptyValue {
			continue
		}

		_, pSumm := summarizePriorityPlan(obj)
		if pSumm != nil {
			activePlans = append(activePlans, *pSumm)
		}

		st := koi.Status(obj)
		if executionReady && !planStatusExecutionReady(st) {
			continue
		}

		openCount := countOpenLinkedBLIs(ctx, sp, id, personaIDs)
		score := openCount
		score += planExecutionStatusBonus(st)
		score += objects.PlanSeatedPersonaBonus(personaIDs, obj)
		// Prefer operational priority_plan over strategic_plan when both have work —
		// strategic plans often accumulate broad links and starve the execution PRI.
		if kind, _ := obj[objects.FieldKeyKind].(string); kind == objects.KindPriorityPlan {
			score += priorityPlanScoreBonus
		}
		// Lower active_order wins (unset ⇒ lowest priority).
		score -= activeOrderPenalty(obj)
		score -= residualTheaterLeadPenaltyFor(obj)
		if score > bestScore {
			bestScore = score
			bestPlan = obj
		}
	}

	bestPlan = SelectBestCandidatePlan(bestPlan, bestScore, candidates)
	pID, pSumm := summarizePriorityPlan(bestPlan)
	return pID, pSumm, activePlans
}

// SelectBestCandidatePlan falls back to first eligible candidate if bestPlan is nil or bestScore is non-positive.
// Terminal plans (complete/archived) are never selected — GH#950.
func SelectBestCandidatePlan(bestPlan map[string]any, bestScore int, candidates []map[string]any) map[string]any {
	if bestPlan != nil && bestScore > 0 && planStatusEligible(koi.Status(bestPlan)) {
		return bestPlan
	}
	for _, c := range candidates {
		if c != nil && planStatusEligible(koi.Status(c)) {
			return c
		}
	}
	return nil
}

// planHasWork returns true if the plan has at least one open (non-terminal) linked BLI.
func planHasWork(ctx context.Context, sp storage.ObjectStorageProvider, planID string) bool {
	return countOpenLinkedBLIs(ctx, sp, planID, nil) > 0
}

func planStatusExecutionReady(st string) bool {
	return objects.PlanStatusExecutionFacing(objects.KindPriorityPlan, st)
}

func planExecutionStatusBonus(st string) int {
	return objects.PlanWhatsNextStatusBonus(objects.KindPriorityPlan, st)
}

func residualTheaterLeadPenaltyFor(obj map[string]any) int {
	if obj == nil {
		return 0
	}
	title, _ := obj[objects.FieldKeyTitle].(string)
	if interactionpolicy.TitleLooksLikeResidualTheater(title) {
		return residualTheaterLeadPenalty
	}
	return 0
}

// activeOrderPenalty returns a score penalty so lower active_order ranks higher.
// Missing/invalid active_order is treated as lowest priority (large penalty) for shovel-ready
// active plans. Exception: execution_locked (in_progress) is top-of-stack (≡ active @ 0).
func activeOrderPenalty(obj map[string]any) int {
	return objects.PlanActiveOrderPenalty(objects.KindPriorityPlan, obj)
}

func bliStatusTerminal(st string) bool {
	// Terminal or halted (error) do not count as open linked work.
	return !objects.BacklogCountsAsOpenWork(st)
}

// preferSeatedPlansWithOpenWork drops hollow matches when the seated persona has
// fuel on another candidate. Unfiltered views keep every candidate.
func preferSeatedPlansWithOpenWork(ctx context.Context, sp storage.ObjectStorageProvider, candidates []map[string]any, personaIDs []string) []map[string]any {
	if len(personaIDs) == 0 || len(candidates) == 0 {
		return candidates
	}
	var fueled []map[string]any
	for _, obj := range candidates {
		id, _ := obj[objects.FieldKeyID].(string)
		if id != emptyValue && countOpenLinkedBLIs(ctx, sp, id, personaIDs) > 0 {
			fueled = append(fueled, obj)
		}
	}
	if len(fueled) == 0 {
		return candidates
	}
	return fueled
}

// countOpenLinkedBLIs returns non-terminal BLIs linked to a plan (child priority_plan_ref).
// personaIDs filters BLIs (unassigned stays eligible). Empty filter counts all open children.
func countOpenLinkedBLIs(ctx context.Context, sp storage.ObjectStorageProvider, planID string, personaIDs []string) int {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	countOpen := func(objs []map[string]any) int {
		now := time.Now().UTC()
		count := 0
		for _, o := range objs {
			ref := koi.GetString(o, objects.FieldKeyPriorityPlanRef)
			if ref != planID {
				continue
			}
			if agentfeed.ObjectHasLiveWait(o, now) {
				continue
			}
			st := koi.Status(o)
			if !hasPersonaMatch(o, personaIDs) {
				continue
			}
			if len(personaIDs) > 0 {
				if !objects.BacklogCountsAsExecutionFuel(st) {
					continue
				}
			} else if bliStatusTerminal(st) {
				continue
			}
			count++
		}
		return count
	}

	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		StatusNotIn(objects.ObjectStatusComplete, objects.ObjectStatusArchived).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPersonaRefs).
		Build())
	if err == nil {
		return countOpen(res.Objects)
	}
	return 0
}

// countLinkedBLIs returns the number of BLIs linked to a plan (including terminal).
// Retained for callers/tests that need total membership; scoring uses countOpenLinkedBLIs.
func countLinkedBLIs(ctx context.Context, sp storage.ObjectStorageProvider, planID string) int {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyStatus).
		Build())
	if err == nil {
		return len(res.Objects)
	}
	return 0
}

func summarizePriorityPlan(obj map[string]any) (string, *WhatsNextPriorityPlan) {
	id := koi.ID(obj)
	if id == emptyValue {
		return "", nil
	}
	return id, &WhatsNextPriorityPlan{ID: id, Title: koi.Title(obj), Status: koi.Status(obj)}
}

func countBacklogByStatus(ctx context.Context, sp storage.ObjectStorageProvider, primaryPlanID string, activePlanIDs []string, personaIDs []string) map[string]int {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	planIDSet := make(map[string]bool)
	if primaryPlanID != emptyValue {
		planIDSet[primaryPlanID] = true
	}
	for _, pid := range activePlanIDs {
		if pid != emptyValue {
			planIDSet[pid] = true
		}
	}

	out := map[string]int{}
	qb := storage.DefaultQueryFactory.
		NotArchived(objects.KindBacklogItem).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyStatus)
	if len(planIDSet) == 1 {
		for pid := range planIDSet {
			qb.AndFilter(objects.FieldKeyPriorityPlanRef, pid)
		}
	} else if len(planIDSet) > 1 {
		pids := make([]string, 0, len(planIDSet))
		for pid := range planIDSet {
			pids = append(pids, pid)
		}
		qb.FilterOp(objects.FieldKeyPriorityPlanRef, "$in", pids)
	}

	allRes, allErr := sp.List(ctx, secCtx, storageCtx, qb.Build())
	if allErr != nil {
		return out
	}

	_ = personaIDs // backlog inventory is plan-scoped; persona filtering applies to plans, not BLIs
	for _, o := range allRes.Objects {
		ref := koi.GetString(o, objects.FieldKeyPriorityPlanRef)
		if len(planIDSet) > 0 && !planIDSet[ref] {
			continue
		}
		st := koi.Status(o)
		if st == emptyValue {
			st = "unknown"
		}
		out[st]++
	}
	return out
}

// countActiveWorkItems returns the total number of items requiring active agent work.
func countActiveWorkItems(counts map[string]int) int {
	return counts["in_progress"] + counts["verifying"] + counts["testing"] + counts["planned"] + counts["blocked"] + counts["validated"] + counts["exploring"]
}

// deriveAgentInstructionFromBacklog evaluates backlog status counts and returns the appropriate agent instruction.
func deriveAgentInstructionFromBacklog(counts map[string]int) string {
	activeWork := countActiveWorkItems(counts)
	if activeWork == 0 && counts["completed"] > 0 {
		return "shutdown"
	}
	if counts["in_progress"] > 0 {
		return "continue"
	}
	if counts["verifying"] > 0 || counts["testing"] > 0 {
		return "execute_tests"
	}
	if activeWork == 0 {
		return "shutdown"
	}
	return ""
}

// priorityPlanScoreBonus biases selection toward execution priority_plan objects.
const priorityPlanScoreBonus = 1_000_000

// residualTheaterLeadPenalty demotes residual/reaffirm PASS-seal columns so an
// unlocked product PRI (active/shovel-ready) can become lead under CAP.
// Must exceed PlanWhatsNextStatusBonus(in_progress)−PlanWhatsNextStatusBonus(active).
// TRACK: follow-up in kernel backlog — remove when residual theater columns are gone.
const residualTheaterLeadPenalty = 600_000

func planStatusEligible(st string) bool {
	return objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, st)
}

func resolvePersonaIDs(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, personaID, agentID string) []string {
	if strings.TrimSpace(personaID) != "" {
		return []string{strings.TrimSpace(personaID)}
	}
	if ref := agentfeed.SeatPersonaRef(projectRoot, agentID); ref != "" {
		return []string{ref}
	}
	return getAgentPersonaIDs(ctx, sp, "")
}

// PersonaLister queries personas from storage.
type PersonaLister interface {
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// GetAgentPersonaIDs resolves the list of persona IDs corresponding to the agent context.
func GetAgentPersonaIDs(ctx context.Context, sp PersonaLister, explicitPersonaID string) []string {
	if explicitPersonaID != "" {
		return []string{explicitPersonaID}
	}
	if sp == nil {
		return nil
	}

	secCtx := pkgctx.GetSecurityContext(ctx)
	if secCtx == nil || len(secCtx.Roles) == 0 {
		return nil
	}

	sysSecCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()
	res, err := sp.List(ctx, sysSecCtx, storageCtx, storage.DefaultQueryFactory.
		NotArchived(objects.KindPersona).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyRole, objects.FieldKeyStatus).
		Build())
	if err != nil || len(res.Objects) == 0 {
		return nil
	}

	var personaIDs []string
	for _, obj := range res.Objects {
		role, _ := obj[objects.FieldKeyRole].(string)
		if role == "" {
			continue
		}
		for _, secRole := range secCtx.Roles {
			if strings.EqualFold(role, secRole) {
				if id, _ := obj[objects.FieldKeyID].(string); id != "" {
					personaIDs = append(personaIDs, id)
				}
				break
			}
		}
	}
	return personaIDs
}

func getAgentPersonaIDs(ctx context.Context, sp storage.ObjectStorageProvider, explicitPersonaID string) []string {
	return GetAgentPersonaIDs(ctx, sp, explicitPersonaID)
}

func hasPersonaMatch(obj map[string]any, personaIDs []string) bool {
	if len(personaIDs) == 0 {
		return true // no filtering
	}
	refsAny := obj[objects.FieldKeyPersonaRefs]
	if refsAny == nil {
		// No persona_refs ⇒ not restricted; available to any agent persona.
		return true
	}
	if refs, ok := refsAny.([]any); ok {
		if len(refs) == 0 {
			return true
		}
		for _, rAny := range refs {
			if r, okStr := rAny.(string); okStr {
				for _, pid := range personaIDs {
					if strings.EqualFold(r, pid) {
						return true
					}
				}
			}
		}
	} else if refStrs, ok := refsAny.([]string); ok {
		if len(refStrs) == 0 {
			return true
		}
		for _, r := range refStrs {
			for _, pid := range personaIDs {
				if strings.EqualFold(r, pid) {
					return true
				}
			}
		}
	}
	return false
}

func listActiveOrPausedConvergenceSessions(ctx context.Context, sp storage.ObjectStorageProvider) []WhatsNextCVSRow {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()
	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		Builder(objects.KindConvergenceSession).
		StatusIn("active", "paused").
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyCurrentPhase, objects.FieldKeyStatus).
		Build())
	if err != nil {
		return nil
	}
	var rows []WhatsNextCVSRow
	for _, obj := range res.Objects {
		id := koi.ID(obj)
		if id == emptyValue {
			continue
		}
		rows = append(rows, WhatsNextCVSRow{
			ID:           id,
			Title:        koi.Title(obj),
			CurrentPhase: koi.GetString(obj, objects.FieldKeyCurrentPhase),
			Status:       koi.Status(obj),
		})
	}
	return rows
}

func pickDefaultMeasureSessionID(rows []WhatsNextCVSRow) string {
	for _, row := range rows {
		t := strings.ToLower(row.Title)
		if strings.Contains(t, "data cell") || strings.Contains(t, "datacell") {
			return row.ID
		}
	}
	if len(rows) > 0 {
		return rows[0].ID
	}
	return ""
}

// RunSchedulerConvergenceMeasureJSON executes scheduler convergence measure as a JSON subprocess.
func RunSchedulerConvergenceMeasureJSON(projectRoot, sessionID string) (map[string]any, error) {
	exe, err := resolveZQKCLIExecutable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), measureSubprocessTimeout)
	defer cancel()
	c := execwrap.CommandContext(ctx, exe, "scheduler", "convergence", "measure", "--format", "json", "--session-id", sessionID)
	zqkenv.WireExecForIsolatedProject(c, projectRoot)
	out, err := c.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("%w: %s", err, string(ee.Stderr))
		}
		return nil, err
	}
	var m map[string]any
	if jerr := json.Unmarshal(out, &m); jerr != nil {
		return nil, jerr
	}
	return m, nil
}

func runSchedulerConvergenceMeasureJSON(projectRoot, sessionID string) (map[string]any, error) {
	return RunSchedulerConvergenceMeasureJSON(projectRoot, sessionID)
}

// resolveZQKCLIExecutable returns the path to the running zqk binary (for subprocess measure).
var resolveZQKCLIExecutable = func() (string, error) {
	if p, err := fileutil.Executable(); err == nil && strings.TrimSpace(p) != "" {
		return p, nil
	}
	if len(os.Args) > 0 {
		return exec.LookPath(os.Args[0])
	}
	return "", fmt.Errorf("cannot resolve CLI executable")
}

// CompressWhatsNextMeasure reduces scheduler convergence measure JSON to a small agent-facing map.
func CompressWhatsNextMeasure(m map[string]any) map[string]any {
	return compressWhatsNextMeasure(m)
}

// compressWhatsNextMeasure reduces scheduler convergence measure JSON to a small agent-facing map.
func compressWhatsNextMeasure(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	rsc, _ := m["rollup_status_core"].(map[string]any)
	if rsc == nil {
		rsc = map[string]any{}
	}
	sug, _ := m["suggested_convergence_session_fields"].(map[string]any)
	if sug == nil {
		sug = map[string]any{}
	}
	pr, _ := sug["phase_router"].(map[string]any)
	if pr == nil {
		pr = map[string]any{}
	}
	out := map[string]any{
		"convergence_session_id":                        m["convergence_session_id"],
		objects.FieldKeyPrimaryMeasurementOutcome:       m[objects.FieldKeyPrimaryMeasurementOutcome],
		objects.FieldKeyPrimaryMeasurementOutcomeDetail: m[objects.FieldKeyPrimaryMeasurementOutcomeDetail],
		objects.FieldKeyDeltaAssessment:                 m[objects.FieldKeyDeltaAssessment],
		"health_watermark_rfc3339":                      m["health_watermark_rfc3339"],
		"had_failure_in_window":                         m["had_failure_in_window"],
		"failing_fingerprints_now":                      m["failing_fingerprints_now"],
		objects.FieldKeyNextActionHint:                  m[objects.FieldKeyNextActionHint],
		objects.FieldKeyReadyForSessionCompletion:       m[objects.FieldKeyReadyForSessionCompletion],
		"phase_router": map[string]any{
			"phase_alignment":           pr["phase_alignment"],
			"suggested_current_phase":   pr["suggested_current_phase"],
			"routing_profile":           pr["routing_profile"],
			"measurement_implied_phase": pr["measurement_implied_phase"],
		},
		"rollup_status":           rsc["rollup_status"],
		"recommended_next_action": rsc["recommended_next_action"],
	}
	if na, ok := sug[objects.FieldKeyNextAction].(string); ok {
		out["next_action_suggested"] = na
	} else {
		out["next_action_suggested"] = nil
	}
	return out
}

const emptyValue = ""

type QueryRequest struct {
	PriorityPlanID string
	SessionID      string
	SkipMeasure    bool
	PersonaID      string
	// AgentID is the swarm seat. When PersonaID is empty, plan selection uses
	// peer_seats[AgentID].persona_ref so Execute matches CLI --agent-id.
	AgentID string
	// SkipPersonaFilter is coordinator duty: Gantt lead across all columns,
	// not the OPERATOR-scoped view. Do not pass a hardcoded orch persona list.
	SkipPersonaFilter bool
}

func Execute(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string, req *QueryRequest) (*WhatsNextOut, error) {
	out := WhatsNextOut{Schema: WhatsNextSchema, BacklogCountsByStatus: map[string]int{}}

	personaIDs := resolvePersonaIDs(ctx, sp, projectRoot, req.PersonaID, req.AgentID)
	if req.SkipPersonaFilter {
		personaIDs = nil
	}

	planID, planSumm, activePlans := resolvePriorityPlanForWhatsNext(ctx, sp, strings.TrimSpace(req.PriorityPlanID), personaIDs)
	out.PriorityPlan = planSumm
	out.ActivePlans = activePlans

	if planID != emptyValue {
		var activePlanIDs []string
		for _, p := range activePlans {
			if p.ID != "" {
				activePlanIDs = append(activePlanIDs, p.ID)
			}
		}
		out.BacklogCountsByStatus = countBacklogByStatus(ctx, sp, planID, activePlanIDs, personaIDs)
		out.AgentInstruction = deriveAgentInstructionFromBacklog(out.BacklogCountsByStatus)
		// Cue uses the selected plan's children only (not the multi-plan aggregate).
		primaryCounts := countBacklogByStatus(ctx, sp, planID, nil, personaIDs)
		if planSumm != nil {
			out.PackagingCue = PriorityPlanPackagingCue(planSumm.ID, planSumm.Title, planSumm.Status, primaryCounts)
		}
	}

	rows := listActiveOrPausedConvergenceSessions(ctx, sp)
	out.ConvergenceSessionsActive = rows

	populateConvergenceMeasure(projectRoot, req, rows, &out)
	populateTelemetryAndTips(projectRoot, &out)
	populateAmbienceAndReadiness(ctx, sp, projectRoot, req, planID, activePlans, &out)
	out.SignedDelegations = LoadSeatDelegations(projectRoot, req.AgentID, personaIDs)
	populateStandingDecisions(ctx, sp, projectRoot, req.AgentID, personaIDs, &out)

	return &out, nil
}

func populateConvergenceMeasure(projectRoot string, req *QueryRequest, rows []WhatsNextCVSRow, out *WhatsNextOut) {
	if req.SkipMeasure {
		out.MeasureSkipReason = "skipped via --skip-measure"
		return
	}
	if req.SessionID != emptyValue {
		out.MeasureSessionID = &req.SessionID
	} else if def := pickDefaultMeasureSessionID(rows); def != emptyValue {
		out.MeasureSessionID = &def
	}

	if out.MeasureSessionID == nil || *out.MeasureSessionID == emptyValue {
		out.MeasureSkipReason = "no --session-id and no active/paused convergence_session"
		return
	}
	measure, err := runSchedulerConvergenceMeasureJSON(projectRoot, *out.MeasureSessionID)
	if err != nil {
		out.MeasureError = err.Error()
		return
	}
	out.MeasureCompressed = compressWhatsNextMeasure(measure)
}

func populateTelemetryAndTips(projectRoot string, out *WhatsNextOut) {
	out.ObserverTips = getObserverTips()
	if sig := EvaluateSearchCompliance(projectRoot); sig != nil {
		out.SearchCompliance = sig
		if sig.SteeringCue != "" {
			out.ObserverTips = append(out.ObserverTips, sig.SteeringCue)
		}
	}
	if spend := EvaluateLLMSpend(projectRoot); spend != nil {
		out.LLMSpend = spend
	}
	if advisories := EvaluateStreamAdvisories(projectRoot); len(advisories) > 0 {
		out.StreamAdvisories = advisories
	}
	out.ObserverTips = AppendGlossaryDiscoveryTip(out.ObserverTips)
	if out.AgentInstruction == "" {
		// Peek only — AdvanceCAPStage runs after stage delivery evidence.
		out.AgentInstruction = SelectCAPInstruction(projectRoot, out.BacklogCountsByStatus)
	}
}

func populateAmbienceAndReadiness(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string, req *QueryRequest, planID string, activePlans []WhatsNextPriorityPlan, out *WhatsNextOut) {
	amb := LoadKernelAmbience(projectRoot)
	var ambientPlanIDs []string
	for _, p := range activePlans {
		if p.ID != "" {
			ambientPlanIDs = append(ambientPlanIDs, p.ID)
		}
	}
	EnrichKernelAmbienceWithWorkflows(ctx, sp, &amb, planID, ambientPlanIDs)
	amb.NoActivePlan = out.PriorityPlan == nil
	ApplySeatOperatingModeIn(&amb, projectRoot, req.AgentID, "")
	out.KernelAmbience = &amb
	out.FillItem = CompileFillItem(&amb)
	out.AgentInstruction = ApplyFillToInstruction(out.AgentInstruction, out.FillItem)
	out.AgentInstruction = PrependStewardProjectionForSeat(out.AgentInstruction, amb.StewardFocus, amb.SeatMode)

	// Evaluate Strategic Readiness and Anticipatory Runway Watermark (delta_runway <= 1)
	if snap, candidates, err := tpm.EvaluateAndReplenishRunway(ctx, sp, projectRoot); err == nil && snap != nil {
		out.RunwayDepth = snap.RunwayDepth
		if snap.IsRunwayDepleted && len(candidates) > 0 {
			top := candidates[0]
			out.StrategicReplenishmentCue = fmt.Sprintf("Watermark delta_runway <= 1 (runway_depth=%d). %d candidate bundle(s) ready for shovel-ready staging. Lead: %s [%s] (%d requirements)", snap.RunwayDepth, len(candidates), top.Title, top.Domain, len(top.RequirementIDs))
		}
	}

	// Materialized View: Probe zero-cost projection and trigger async background recovery if disrupted
	lite, recoverErr := GetOrRecoverPayload(ctx, sp, projectRoot, DefaultStalenessTolerance)
	if recoverErr != nil {
		logging.LogSwallowedError(recoverErr)
	}
	if lite != nil {
		out.MaterializedViewStale = lite.Stale
		out.MaterializedViewRecovering = lite.Recovering
		out.MaterializedViewDegradedReason = lite.DegradedReason
	}

	// Ingest Pipeline Telemetry Feedback and Convergence Cues
	if feedback, err := LoadPipelineTelemetrySummary(projectRoot); err == nil && feedback != nil {
		out.PipelineFeedback = feedback
		out.PipelineConvergenceCue = EvaluatePipelineConvergenceCue(feedback)
	}

	if reachability := EvaluateSampleReachabilityFromStorage(ctx, sp, time.Now().UTC()); len(reachability) > 0 {
		out.SampleReachability = reachability
	}
}

// LoadStandingDecisions returns active standing decisions and delegations applicable to the seat/project.
func LoadStandingDecisions(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, agentID string, personaIDs []string) ([]decisioninbox.StandingDecision, []decisioninbox.StandingDecision) {
	if sp == nil {
		return nil, nil
	}
	projectScope := ""
	if trimmed := strings.TrimSpace(projectRoot); trimmed != "" {
		projectScope = filepath.Base(trimmed)
	}
	decisions, delegations, err := decisioninbox.ListStandingForSeat(ctx, sp, projectScope, agentID, personaIDs, time.Now().UTC())
	if err != nil {
		logging.LogSwallowedError(err)
		return nil, nil
	}
	return decisions, delegations
}

// CountOpenQuestions returns the number of unanswered approval questions in the decision inbox.
func CountOpenQuestions(ctx context.Context, sp storage.ObjectStorageProvider) int {
	if sp == nil {
		return 0
	}
	questions, err := decisioninbox.ListOpenQuestions(ctx, sp)
	if err != nil {
		logging.LogSwallowedError(err)
		return 0
	}
	return len(questions)
}

func populateStandingDecisions(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, agentID string, personaIDs []string, out *WhatsNextOut) {
	if out == nil {
		return
	}
	out.StandingDecisions, out.Delegations = LoadStandingDecisions(ctx, sp, projectRoot, agentID, personaIDs)
	out.OpenQuestionsCount = CountOpenQuestions(ctx, sp)
}
