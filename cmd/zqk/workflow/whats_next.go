package workflow

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const whatsNextSchema = "zqk_whats_next_v1"

// whatsNextOut is the zqk_whats_next_v1 composite document.
type whatsNextOut struct {
	Schema                         string                                `json:"schema"`
	PriorityPlan                   *whatsNextPriorityPlan                `json:"priority_plan"`
	ActivePlans                    []whatsNextPriorityPlan               `json:"active_plans,omitempty"`
	BacklogCountsByStatus          map[string]int                        `json:"backlog_counts_by_status"`
	ConvergenceSessionsActive      []whatsNextCVSRow                     `json:"convergence_sessions_active"`
	MeasureSessionID               *string                               `json:"measure_session_id"`
	MeasureCompressed              map[string]any                        `json:"measure_compressed,omitempty"`
	MeasureSkipReason              string                                `json:"measure_skip_reason,omitempty"`
	MeasureError                   string                                `json:"measure_error,omitempty"`
	AgentInstruction               string                                `json:"agent_instruction,omitempty"`
	PackagingCue                   string                                `json:"packaging_cue,omitempty"`
	ObserverTips                   []string                              `json:"observer_tips,omitempty"`
	Correspondence                 *whatsNextCorrespondence              `json:"correspondence,omitempty"`
	KernelAmbience                 *whatsnext.KernelAmbience             `json:"kernel_ambience,omitempty"`
	FillItem                       *whatsnext.FillItem                   `json:"fill_item,omitempty"`
	GuidingStep                    *whatsNextGuidingStep                 `json:"guiding_step,omitempty"`
	OpenBlockerIDs                 []string                              `json:"-"`
	Waiting                        bool                                  `json:"waiting,omitempty"`
	LiveWaitIDs                    []string                              `json:"live_wait_ids,omitempty"`
	StrategicReplenishmentCue      string                                `json:"strategic_replenishment_cue,omitempty"`
	RunwayDepth                    int                                   `json:"runway_depth,omitempty"`
	MaterializedViewStale          bool                                  `json:"materialized_view_stale,omitempty"`
	MaterializedViewRecovering     bool                                  `json:"materialized_view_recovering,omitempty"`
	MaterializedViewDegradedReason string                                `json:"materialized_view_degraded_reason,omitempty"`
	RemedyRecipes                  []string                              `json:"remedy_recipes,omitempty"`
	RemedyReport                   *pkgsystem.RemedyReport               `json:"remedy_report,omitempty"`
	SearchCompliance               *interceptor.ComplianceSteeringSignal `json:"search_compliance,omitempty"`
	LLMSpend                       *whatsnext.LLMSpendSummary            `json:"llm_spend,omitempty" yaml:"llm_spend,omitempty"`
	StreamAdvisories               []observerpkg.StreamRecommendation    `json:"stream_advisories,omitempty" yaml:"stream_advisories,omitempty"`
	OffMainEvidenceAdvisories      []gitevidence.OffMainEvidenceItem     `json:"off_main_evidence_advisories,omitempty" yaml:"off_main_evidence_advisories,omitempty"`
	SignedDelegations              []whatsnext.WhatsNextDelegation       `json:"signed_delegations,omitempty" yaml:"signed_delegations,omitempty"`
	SampleReachability             []whatsnext.SampleReachabilitySignal  `json:"sample_reachability,omitempty" yaml:"sample_reachability,omitempty"`
	StandingDecisions              []decisioninbox.StandingDecision      `json:"standing_decisions,omitempty" yaml:"standing_decisions,omitempty"`
	Delegations                    []decisioninbox.StandingDecision      `json:"delegations,omitempty" yaml:"delegations,omitempty"`
	OpenQuestionsCount             int                                   `json:"open_questions_count,omitempty" yaml:"open_questions_count,omitempty"`
}

// whatsNextGuidingStep is compiled hunger from the interaction policy.
type whatsNextGuidingStep struct {
	Event       string `json:"event"`
	PolicyID    string `json:"policy_id,omitempty"`
	GuidingStep string `json:"guiding_step"`
	CommandHint string `json:"command_hint,omitempty"`
	Hydrated    bool   `json:"hydrated"`
}

// whatsNextCorrespondence is persona/agent-scoped mesh receipt context.
type whatsNextCorrespondence struct {
	PersonaID             string                         `json:"persona_id,omitempty"`
	AgentID               string                         `json:"agent_id,omitempty"`
	InboxUnacked          []agentfeed.CorrespondenceItem `json:"inbox_unacked"`
	OutboxAwaitingPeerAck []agentfeed.CorrespondenceItem `json:"outbox_awaiting_peer_ack"`
	RegisteredCallbacks   []agentfeed.PeerAckAwait       `json:"registered_callbacks,omitempty"`
	ActiveAgentTask       *whatsNextActiveTask           `json:"active_agent_task,omitempty"`
	NextActionHint        string                         `json:"next_action_hint,omitempty"`
	SkipReason            string                         `json:"skip_reason,omitempty"`
}

type whatsNextActiveTask struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
}

type whatsNextPriorityPlan struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Shaped bool   `json:"shaped,omitempty"`
}

type whatsNextCVSRow struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	CurrentPhase string `json:"current_phase"`
	Status       string `json:"status"`
}

// NewWhatsNextCmd returns workflow whats-next command.
func NewWhatsNextCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewWorkflowWhatsNextCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runWhatsNext)
	cli.RequireStorage(cmd, true)
	return cmd
}

// Cap stage selection is owned by pkg/workflow/whatsnext (peek + starve→grooming).

func runWhatsNext(cmd *cobra.Command, args []string) error {
	if _, err := cli.RequireInitializedProjectRoot(cmd); err != nil {
		return err
	}
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		priFlag := flags.String(cmd, "priority-plan")
		cvsFlag := flags.String(cmd, "session-id")
		skipMeasure := flags.Bool(cmd, "skip-measure")
		personaFlag := flags.String(cmd, "persona-id")
		agentIDFlag := flags.String(cmd, "agent-id")
		syncSweep := flags.Bool(cmd, "sync-sweep")
		if err := flags.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(agentIDFlag) == emptyValue {
			agentIDFlag = strings.TrimSpace(zqkenv.AgentID().Get())
		}

		projectRoot := proc.ProjectRoot()
		if projectRoot == emptyValue {
			projectRoot = cli.ResolveProjectRoot(".")
		}

		if syncSweep {
			return runWhatsNextSyncSweep(cmd, args, proc, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag, skipMeasure)
		}

		return runWhatsNextLite(cmd, args, proc, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag, skipMeasure)
	})(cmd, args)
}

func runWhatsNextLite(cmd *cobra.Command, args []string, proc *cli.Processor, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag string, skipMeasure bool) error {
	ctx, sp, out := initWhatsNextContext(proc)

	// Strict default hot path: read pre-computed zero-cost projection (<5ms SLA)
	lite, liteErr := whatsnext.GetOrRecoverPayload(ctx, sp, projectRoot, whatsnext.DefaultStalenessTolerance)
	if liteErr != nil && proc != nil && proc.Logger() != nil {
		logging.FluentEvent(proc.Logger()).Debug("Whats-next lite payload recovery fallback").String("error", liteErr.Error()).Log()
	}

	explicit := strings.TrimSpace(priFlag)
	if shouldSyncSweepFromLite(ctx, sp, projectRoot, explicit, personaFlag, agentIDFlag, lite) {
		return runWhatsNextSyncSweep(cmd, args, proc, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag, skipMeasure)
	}

	if lite != nil {
		populateWhatsNextFromLite(ctx, sp, projectRoot, explicit, personaFlag, agentIDFlag, lite, &out)
	}

	applyWhatsNextTelemetrySignals(&out, projectRoot)
	out.SampleReachability = whatsnext.EvaluateSampleReachabilityFromStorage(ctx, sp, time.Now().UTC())

	secCtx := pkgctx.GetSecurityContext(ctx)
	personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
	activeTask := resolveLiteActiveTask(lite, secCtx, personaIDs)

	if activeTask == nil && secCtx != nil && secCtx.AccountID == objects.DefaultSystemAccountID {
		out.AgentInstruction = whatsnext.SelectCAPInstruction(projectRoot, out.BacklogCountsByStatus)
	}

	out.Correspondence = buildWhatsNextCorrespondence(projectRoot, strings.TrimSpace(agentIDFlag), strings.TrimSpace(personaFlag), personaIDs, activeTask)
	out.SignedDelegations = whatsnext.LoadSeatDelegations(projectRoot, strings.TrimSpace(agentIDFlag), personaIDs)

	amb := whatsnext.LoadKernelAmbience(projectRoot)
	primaryPlanID := ""
	if out.PriorityPlan != nil {
		primaryPlanID = out.PriorityPlan.ID
	}
	applyWhatsNextLiveWaits(ctx, sp, projectRoot, primaryPlanID, strings.TrimSpace(agentIDFlag), &out, time.Now().UTC())
	enrichWhatsNextKernelAmbience(ctx, sp, &amb, primaryPlanID, out.ActivePlans)
	finalizeWhatsNextAmbienceAndDrive(&out, &amb, ctx, sp, projectRoot, personaFlag, agentIDFlag, personaIDs)

	applyWhatsNextStrategicReplenishment(ctx, sp, projectRoot, &out, lite)
	applyOffMainEvidenceAdvisories(ctx, sp, &out, projectRoot)
	applyWhatsNextStandingDecisions(ctx, sp, &out, projectRoot, strings.TrimSpace(agentIDFlag), personaIDs)
	applyLiteMeasureState(projectRoot, strings.TrimSpace(cvsFlag), skipMeasure, &out)

	return renderWhatsNextOutput(cmd, projectRoot, out)
}

func resolveLiteCandidatePlan(explicit string, lite *whatsnext.WhatsNextLitePayload) (string, string) {
	if explicit != emptyValue {
		if lite == nil {
			return explicit, ""
		}
		if lite.LeadPlan != nil && lite.LeadPlan.ID == explicit {
			return explicit, lite.LeadPlan.Status
		}
		for _, p := range lite.ActivePlans {
			if p.ID == explicit {
				return explicit, p.Status
			}
		}
		return explicit, ""
	}
	if lite == nil {
		return "", ""
	}
	if lite.LeadPlan != nil && strings.TrimSpace(lite.LeadPlan.ID) != "" {
		return lite.LeadPlan.ID, lite.LeadPlan.Status
	}
	if len(lite.ActivePlans) > 0 {
		return lite.ActivePlans[0].ID, lite.ActivePlans[0].Status
	}
	return "", ""
}

func shouldSyncSweepFromLite(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, explicit, personaFlag, agentIDFlag string, lite *whatsnext.WhatsNextLitePayload) bool {
	if sp == nil {
		return false
	}
	candidatePlanID, candidatePlanStatus := resolveLiteCandidatePlan(explicit, lite)
	if candidatePlanID != "" {
		if whatsnext.IsPlanStatusCompleted(candidatePlanStatus) {
			return true
		}
		return whatsnext.IsCachedPlanStale(ctx, sp, &whatsnext.WhatsNextPriorityPlan{
			ID:     candidatePlanID,
			Status: candidatePlanStatus,
		})
	}
	if lite != nil && (lite.LeadPlan == nil || lite.Stale) {
		personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
		columnIDs := planPersonaFilter(ctx, sp, projectRoot, agentIDFlag, personaIDs)
		_, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, columnIDs)
		if summ == nil && len(columnIDs) > 0 {
			_, summ, _ = resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
		}
		return summ != nil
	}
	return false
}

func populateWhatsNextFromLite(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, explicit, personaFlag, agentIDFlag string, lite *whatsnext.WhatsNextLitePayload, out *whatsNextOut) {
	out.MaterializedViewStale = lite.Stale
	out.MaterializedViewRecovering = lite.Recovering
	out.MaterializedViewDegradedReason = lite.DegradedReason
	out.RunwayDepth = lite.RunwayDepth

	for _, p := range lite.ActivePlans {
		if strings.TrimSpace(p.Title) == "" || whatsnext.IsPlanStatusCompleted(p.Status) {
			continue
		}
		out.ActivePlans = append(out.ActivePlans, whatsNextPriorityPlan{
			ID:     p.ID,
			Title:  p.Title,
			Status: p.Status,
		})
	}

	out.PriorityPlan, out.ActivePlans = resolvePriorityPlanFromLite(ctx, sp, projectRoot, explicit, personaFlag, agentIDFlag, lite, out.ActivePlans)

	if out.PriorityPlan == nil && len(lite.Plans) > 0 {
		if leadNode, ranked := whatsnext.EvaluatePhiLead(lite.Plans, nil); len(ranked) > 0 && leadNode != nil && strings.TrimSpace(leadNode.Title) != "" && !whatsnext.IsPlanStatusCompleted(leadNode.Status) {
			out.PriorityPlan = &whatsNextPriorityPlan{
				ID:     leadNode.ID,
				Title:  leadNode.Title,
				Status: leadNode.Status,
			}
		}
	}

	if out.PriorityPlan != nil && whatsnext.IsPlanStatusCompleted(out.PriorityPlan.Status) {
		out.PriorityPlan = nil
	}

	populateLiteBacklogAndInstruction(ctx, sp, lite, out)

	for _, row := range lite.ConvergenceSessions {
		out.ConvergenceSessionsActive = append(out.ConvergenceSessionsActive, whatsNextCVSRow{
			ID:           row.ID,
			Title:        row.Title,
			CurrentPhase: row.CurrentPhase,
			Status:       row.Status,
		})
	}
}

func resolvePriorityPlanFromLite(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, explicit, personaFlag, agentIDFlag string, lite *whatsnext.WhatsNextLitePayload, activePlans []whatsNextPriorityPlan) (*whatsNextPriorityPlan, []whatsNextPriorityPlan) {
	if explicit != emptyValue {
		return resolveExplicitPlanFromLite(ctx, sp, explicit, lite), activePlans
	}
	if lite.LeadPlan != nil && strings.TrimSpace(lite.LeadPlan.Title) != "" && !whatsnext.IsPlanStatusCompleted(lite.LeadPlan.Status) {
		return &whatsNextPriorityPlan{
			ID:     lite.LeadPlan.ID,
			Title:  lite.LeadPlan.Title,
			Status: lite.LeadPlan.Status,
		}, activePlans
	}
	if len(activePlans) > 0 {
		p := activePlans[0]
		return &whatsNextPriorityPlan{ID: p.ID, Title: p.Title, Status: p.Status}, activePlans
	}
	if sp != nil {
		personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
		columnIDs := planPersonaFilter(ctx, sp, projectRoot, agentIDFlag, personaIDs)
		_, summ, act := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, columnIDs)
		if summ == nil && len(columnIDs) > 0 {
			_, summ, act = resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
		}
		if summ != nil {
			return summ, act
		}
	}
	return nil, activePlans
}

func resolveExplicitPlanFromLite(ctx context.Context, sp storage.ObjectStorageProvider, explicit string, lite *whatsnext.WhatsNextLitePayload) *whatsNextPriorityPlan {
	if lite.LeadPlan != nil && lite.LeadPlan.ID == explicit && strings.TrimSpace(lite.LeadPlan.Title) != "" {
		return &whatsNextPriorityPlan{
			ID:     lite.LeadPlan.ID,
			Title:  lite.LeadPlan.Title,
			Status: lite.LeadPlan.Status,
		}
	}
	for _, p := range lite.ActivePlans {
		if p.ID == explicit && strings.TrimSpace(p.Title) != "" {
			return &whatsNextPriorityPlan{
				ID:     p.ID,
				Title:  p.Title,
				Status: p.Status,
			}
		}
	}
	if sp != nil {
		if _, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil); summ != nil {
			return summ
		}
	}
	return &whatsNextPriorityPlan{ID: explicit}
}

func populateLiteBacklogAndInstruction(ctx context.Context, sp storage.ObjectStorageProvider, lite *whatsnext.WhatsNextLitePayload, out *whatsNextOut) {
	if out.PriorityPlan != nil {
		if counts, ok := lite.BacklogCountsByPlan[out.PriorityPlan.ID]; ok && len(counts) > 0 {
			copied := make(map[string]int, len(counts))
			for st, n := range counts {
				copied[st] = n
			}
			out.BacklogCountsByStatus = copied
			out.OpenBlockerIDs = applyOpenBlockerShovelReadyFilter(ctx, sp, out.PriorityPlan.ID, out.BacklogCountsByStatus)
		} else if sp != nil {
			out.BacklogCountsByStatus = countBacklogByStatus(ctx, sp, out.PriorityPlan.ID, nil)
			_, out.OpenBlockerIDs = openBlockerAffectedBacklog(ctx, sp, out.PriorityPlan.ID)
		}
	}
	if len(out.BacklogCountsByStatus) == 0 && len(lite.TotalBacklogCounts) > 0 && out.PriorityPlan == nil {
		out.BacklogCountsByStatus = lite.TotalBacklogCounts
	}
	if out.BacklogCountsByStatus == nil {
		out.BacklogCountsByStatus = map[string]int{}
	}

	if out.PriorityPlan != nil {
		if cue, ok := lite.PackagingCuesByPlan[out.PriorityPlan.ID]; ok && cue != "" {
			out.PackagingCue = cue
		} else {
			out.PackagingCue = whatsnext.PriorityPlanPackagingCue(out.PriorityPlan.ID, out.PriorityPlan.Title, out.PriorityPlan.Status, out.BacklogCountsByStatus)
		}
		if inst, ok := lite.AgentInstructionsByPlan[out.PriorityPlan.ID]; ok {
			out.AgentInstruction = inst
		}
	}
	if out.AgentInstruction == "" {
		out.AgentInstruction = deriveAgentInstructionFromCounts(out.BacklogCountsByStatus, "continue")
	}
}

func deriveAgentInstructionFromCounts(counts map[string]int, fallback string) string {
	totalWork := counts["in_progress"] + counts["verifying"] + counts["planned"] + counts["blocked"] + counts["validated"] + counts["exploring"]
	if totalWork == 0 && counts["completed"] > 0 {
		return "shutdown"
	}
	if counts["in_progress"] > 0 {
		return "continue"
	}
	if counts["verifying"] > 0 {
		return "execute_tests"
	}
	if totalWork == 0 {
		return "shutdown"
	}
	return fallback
}

func resolveLiteActiveTask(lite *whatsnext.WhatsNextLitePayload, secCtx *pkgctx.SecurityContext, personaIDs []string) map[string]any {
	if lite == nil || len(lite.ActiveTasksByAssignee) == 0 {
		return nil
	}
	var matchedNode *whatsnext.ActiveTaskNode
	if secCtx != nil && secCtx.AccountID != "" {
		matchedNode = lite.ActiveTasksByAssignee[secCtx.AccountID]
	}
	if matchedNode == nil {
		for _, pid := range personaIDs {
			if node, ok := lite.ActiveTasksByAssignee[pid]; ok {
				matchedNode = node
				break
			}
		}
	}
	if matchedNode == nil {
		return nil
	}
	return map[string]any{
		objects.FieldKeyID:     matchedNode.ID,
		objects.FieldKeyStatus: matchedNode.Status,
		objects.FieldKeyTitle:  matchedNode.Title,
	}
}

func applyLiteMeasureState(projectRoot, cvsID string, skipMeasure bool, out *whatsNextOut) {
	if skipMeasure {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "--skip-measure"
		return
	}
	if cvsID != emptyValue {
		out.MeasureSessionID = &cvsID
		applyWhatsNextMeasureInvocation(projectRoot, cvsID, out)
		return
	}
	out.MeasureCompressed = nil
	if len(out.ConvergenceSessionsActive) == 0 {
		out.MeasureSkipReason = "no --session-id and no active/paused convergence_session"
		return
	}
	out.MeasureSkipReason = "zero-cost hot path (use --session-id or --sync-sweep to measure)"
}

func applyWhatsNextMeasureInvocation(projectRoot, cvsID string, out *whatsNextOut) {
	raw, err := runSchedulerConvergenceMeasureJSON(projectRoot, cvsID)
	if err != nil {
		out.MeasureCompressed = nil
		out.MeasureError = err.Error()
		return
	}
	out.MeasureCompressed = compressWhatsNextMeasure(raw)
}

func runWhatsNextSyncSweep(cmd *cobra.Command, args []string, proc *cli.Processor, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag string, skipMeasure bool) error {
	ctx, sp, out := initWhatsNextContext(proc)

	personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
	columnIDs := planPersonaFilter(ctx, sp, projectRoot, agentIDFlag, personaIDs)

	planID, planSumm, activePlans := resolvePriorityPlanForWhatsNext(ctx, sp, strings.TrimSpace(priFlag), columnIDs)
	if planSumm == nil && len(columnIDs) > 0 {
		planID, planSumm, activePlans = resolvePriorityPlanForWhatsNext(ctx, sp, strings.TrimSpace(priFlag), nil)
	}
	out.PriorityPlan = planSumm
	out.ActivePlans = activePlans

	// Matrix-Gated Autonomy: Removed arbitrary processVerifyingItems loop.
	// Lifecycle transitions must be governed natively by a verification_matrix.

	if planID != emptyValue {
		out.BacklogCountsByStatus = countBacklogByStatus(ctx, sp, planID, columnIDs)
		_, out.OpenBlockerIDs = openBlockerAffectedBacklog(ctx, sp, planID)
		out.AgentInstruction = deriveAgentInstructionFromCounts(out.BacklogCountsByStatus, "")
		if planSumm != nil {
			out.PackagingCue = whatsnext.PriorityPlanPackagingCue(planSumm.ID, planSumm.Title, planSumm.Status, out.BacklogCountsByStatus)
		}
	}

	secCtx := pkgctx.GetSecurityContext(ctx)
	rows := listActiveOrPausedConvergenceSessions(ctx, sp)
	out.ConvergenceSessionsActive = rows

	activeTask := findActiveAgentTaskForSyncSweep(ctx, sp, secCtx, personaIDs)
	taskPrompt := buildSyncSweepTaskPrompt(ctx, sp, secCtx, projectRoot, activeTask, rows)
	resolveSyncSweepInstruction(ctx, sp, secCtx, projectRoot, taskPrompt, &out)

	if out.AgentInstruction == "cap_stage_metrics" {
		ev := logging.FluentEvent(proc.Logger()).Info("Executing CAP stage: metrics").
			String("priority_plan", planID).
			Int("active_sessions", len(rows))
		for status, count := range out.BacklogCountsByStatus {
			ev = ev.Int("backlog_"+status, count)
		}
		ev.Log()
	}

	cvsID := strings.TrimSpace(cvsFlag)
	if cvsID == emptyValue {
		cvsID = pickDefaultMeasureSessionID(rows)
	}
	if cvsID != emptyValue {
		out.MeasureSessionID = &cvsID
	} else {
		out.MeasureSessionID = nil
	}
	applySyncSweepMeasureState(projectRoot, cvsID, skipMeasure, &out)

	applyWhatsNextTelemetrySignals(&out, projectRoot)
	out.SampleReachability = whatsnext.EvaluateSampleReachabilityFromStorage(ctx, sp, time.Now().UTC())
	out.Correspondence = buildWhatsNextCorrespondence(projectRoot, strings.TrimSpace(agentIDFlag), strings.TrimSpace(personaFlag), personaIDs, activeTask)
	out.SignedDelegations = whatsnext.LoadSeatDelegations(projectRoot, strings.TrimSpace(agentIDFlag), personaIDs)
	applyWhatsNextLiveWaits(ctx, sp, projectRoot, planID, strings.TrimSpace(agentIDFlag), &out, time.Now().UTC())

	amb := whatsnext.LoadKernelAmbience(projectRoot)
	enrichWhatsNextKernelAmbience(ctx, sp, &amb, planID, activePlans)
	finalizeWhatsNextAmbienceAndDrive(&out, &amb, ctx, sp, projectRoot, personaFlag, agentIDFlag, personaIDs)

	// Evaluate Strategic Readiness and Anticipatory Runway Watermark (delta_runway <= 1)
	applyWhatsNextStrategicReplenishment(ctx, sp, projectRoot, &out, nil)
	applyOffMainEvidenceAdvisories(ctx, sp, &out, projectRoot)
	applyWhatsNextStandingDecisions(ctx, sp, &out, projectRoot, strings.TrimSpace(agentIDFlag), personaIDs)

	// Materialized View: Synchronously rebuild and persist zero-cost projection
	syncWhatsNextMaterializedView(ctx, sp, secCtx, proc, projectRoot, &out)

	return renderWhatsNextOutput(cmd, projectRoot, out)
}

func findActiveAgentTaskForSyncSweep(ctx context.Context, sp workflowStorage, secCtx *pkgctx.SecurityContext, personaIDs []string) map[string]any {
	if secCtx == nil || (len(personaIDs) == 0 && secCtx.AccountID == "") {
		return nil
	}
	listRes, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.DefaultQueryFactory.
		Builder(objects.KindAgentTask).
		StatusIn(objects.ObjectStatusInProgress, objects.ObjectStatusProposed).
		Build())
	if err != nil {
		return nil
	}

	var bestProposed map[string]any
	for _, obj := range listRes.Objects {
		status := koi.Status(obj)
		if status != objects.ObjectStatusInProgress && status != objects.ObjectStatusProposed {
			continue
		}
		if !agentTaskMatchesAssignee(obj, secCtx.AccountID, personaIDs) {
			continue
		}
		// Prefer in_progress over proposed so READY claims cannot ignore open work.
		if status == objects.ObjectStatusInProgress {
			return obj
		}
		if bestProposed == nil {
			bestProposed = obj
		}
	}
	return bestProposed
}

func agentTaskMatchesAssignee(obj map[string]any, accountID string, personaIDs []string) bool {
	assignee := koi.GetString(obj, objects.FieldKeyAssigneePersonaRef)
	if assignee == accountID && accountID != "" {
		return true
	}
	for _, pid := range personaIDs {
		if assignee == pid {
			return true
		}
	}
	return false
}

func buildSyncSweepTaskPrompt(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot string, activeTask map[string]any, rows []whatsNextCVSRow) string {
	if activeTask == nil {
		return ""
	}
	taskDesc := koi.GetString(activeTask, objects.FieldKeyDescription)
	if agentprompt.IsTaskEnvelope(taskDesc) {
		return taskDesc
	}

	planRef := koi.GetString(activeTask, objects.FieldKeyPipelineRef)
	var planTitle string
	if planRef != "" {
		if planObj, err := sp.Read(ctx, secCtx, planRef); err == nil && planObj != nil {
			planTitle = koi.Title(planObj)
		}
	}

	var stepsStr strings.Builder
	if steps := koi.GetSlice(activeTask, objects.FieldKeyTaskSteps); steps != nil {
		for _, stepAny := range steps {
			if step, ok := stepAny.(map[string]any); ok {
				title := koi.Title(step)
				desc := koi.GetString(step, objects.FieldKeyDescription)
				status := koi.Status(step)
				stepCmd := koi.GetString(step, objects.FieldKeyCommand)
				fmt.Fprintf(&stepsStr, "- **%s** [%s]: %s\n", title, status, desc)
				if stepCmd != "" {
					fmt.Fprintf(&stepsStr, "  Command: `%s`\n", stepCmd)
				}
			}
		}
	}

	var sessionIDStr string
	if len(rows) > 0 {
		sessionIDStr = rows[0].ID
	}
	targetAgent := koi.GetString(activeTask, objects.FieldKeyAssigneePersonaRef)
	taskOpts := agentprompt.TaskPromptOptions{
		PlanTitle:     planTitle,
		PlanID:        planRef,
		SessionID:     sessionIDStr,
		TargetAgent:   targetAgent,
		PersonaID:     targetAgent,
		Capability:    "native_execution",
		TaskTitle:     koi.Title(activeTask),
		TaskContext:   taskDesc,
		ValidationDSL: stepsStr.String(),
		IncludeTDD:    true,
	}
	if promptData, err := agentprompt.BuildTaskPrompt(ctx, sp, secCtx, projectRoot, taskOpts); err == nil {
		return promptData
	}
	return ""
}

func resolveSyncSweepInstruction(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, projectRoot, taskPrompt string, out *whatsNextOut) {
	if taskPrompt != "" {
		out.AgentInstruction = taskPrompt
		return
	}
	if secCtx != nil && secCtx.AccountID == objects.DefaultSystemAccountID {
		out.AgentInstruction = whatsnext.SelectCAPInstruction(projectRoot, out.BacklogCountsByStatus)
		return
	}
	if out.AgentInstruction == "continue" || out.AgentInstruction == "" {
		if promptData, err := agentprompt.BuildOnboardingPrompt(ctx, sp, 3000); err == nil {
			out.AgentInstruction = promptData
		} else {
			out.AgentInstruction = "continue" // fallback
		}
	}
}

func applySyncSweepMeasureState(projectRoot, cvsID string, skipMeasure bool, out *whatsNextOut) {
	if skipMeasure {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "--skip-measure"
		return
	}
	if cvsID == emptyValue {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "no --session-id and no active/paused convergence_session"
		return
	}
	applyWhatsNextMeasureInvocation(projectRoot, cvsID, out)
}

func syncWhatsNextMaterializedView(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, proc *cli.Processor, projectRoot string, out *whatsNextOut) {
	rebuildView := whatsnext.NewWhatsNextMaterializedView(projectRoot)
	if err := rebuildView.ScanFromStorageWithSecurity(ctx, sp, secCtx); err == nil {
		if saveErr := rebuildView.SaveToLiteFile(); saveErr != nil && proc != nil && proc.Logger() != nil {
			logging.FluentEvent(proc.Logger()).Warn("Failed to save refreshed whats-next lite file").String("error", saveErr.Error()).Log()
		}
		out.MaterializedViewStale = false
		out.MaterializedViewRecovering = false
		out.MaterializedViewDegradedReason = ""
		return
	}

	lite, recErr := whatsnext.GetOrRecoverPayload(ctx, sp, projectRoot, whatsnext.DefaultStalenessTolerance)
	if recErr != nil && proc != nil && proc.Logger() != nil {
		logging.FluentEvent(proc.Logger()).Debug("Failed to recover whats-next lite payload").String("error", recErr.Error()).Log()
	}
	if lite != nil {
		out.MaterializedViewStale = lite.Stale
		out.MaterializedViewRecovering = lite.Recovering
		out.MaterializedViewDegradedReason = lite.DegradedReason
	}
}

func resolvePriorityPlanForWhatsNext(ctx context.Context, sp workflowStorage, explicit string, personaIDs []string) (planID string, summ *whatsNextPriorityPlan, activePlans []whatsNextPriorityPlan) {
	secCtx := pkgctx.GetSecurityContext(ctx)
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	// 1. Explicit plan request always wins — no work check needed.
	if explicit != emptyValue {
		if pID, pSumm, found := lookupExplicitWhatsNextPlan(ctx, sp, secCtx, explicit, personaIDs); found {
			return pID, pSumm, nil
		}
	}

	// 2. Collect all candidate plans (execution + grooming next-columns).
	candidates := collectWhatsNextPlanCandidates(ctx, sp, secCtx, explicit, personaIDs)
	if len(candidates) == 0 {
		if len(personaIDs) > 0 {
			return resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
		}
		return "", nil, nil
	}

	candidates = preferSeatedPlansWithOpenWork(ctx, sp, candidates, personaIDs)
	return selectBestWhatsNextPlan(ctx, sp, candidates, personaIDs)
}

func lookupExplicitWhatsNextPlan(ctx context.Context, sp workflowStorage, secCtx *pkgctx.SecurityContext, explicit string, personaIDs []string) (string, *whatsNextPriorityPlan, bool) {
	if obj, ok := whatsnext.FindExplicitPlanObject(ctx, sp, secCtx, explicit, personaIDs); ok {
		pID, pSumm := summarizePriorityPlan(obj)
		return pID, pSumm, true
	}
	return "", nil, false
}

func collectWhatsNextPlanCandidates(ctx context.Context, sp workflowStorage, secCtx *pkgctx.SecurityContext, explicit string, personaIDs []string) []map[string]any {
	storageCtx := pkgctx.GetStorageContext()
	fields := []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs}
	var candidates []map[string]any
	for _, st := range objects.PlanWhatsNextCandidateStatuses() {
		for _, kind := range []string{objects.KindPriorityPlan, objects.KindStrategicPlan} {
			res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
				ByStatus(kind, st).
				IncludeFields(fields...).
				Build())
			if err != nil {
				continue
			}
			for _, obj := range res.Objects {
				if hasPersonaMatch(obj, personaIDs) {
					candidates = append(candidates, obj)
				}
			}
		}
	}
	candidates = filterStarterWhatsNextCandidates(ctx, sp, explicit, candidates)
	if len(candidates) > 0 {
		return candidates
	}

	// Fallback broad list in case status filtering missed some (excluding terminal/archived)
	for _, kind := range []string{objects.KindPriorityPlan, objects.KindStrategicPlan} {
		res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			Builder(kind).
			StatusNotIn(objects.ObjectStatusComplete, objects.ObjectStatusArchived, "cancelled").
			IncludeFields(fields...).
			Build())
		if err != nil {
			continue
		}
		for _, obj := range res.Objects {
			st := strings.ToLower(strings.TrimSpace(koi.Status(obj)))
			if (objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, st) || st == objects.ObjectStatusPlanned || st == objects.ObjectStatusOriginated || st == "draft" || st == "proposed") && hasPersonaMatch(obj, personaIDs) {
				candidates = append(candidates, obj)
			}
		}
	}
	return filterStarterWhatsNextCandidates(ctx, sp, explicit, candidates)
}

func filterStarterWhatsNextCandidates(ctx context.Context, sp workflowStorage, explicit string, items []map[string]any) []map[string]any {
	if explicit != emptyValue {
		return items
	}
	hasNonStarter := whatsnext.HasNonStarterStrategicObjects(ctx, sp)
	if !hasNonStarter {
		for _, obj := range items {
			if !whatsnext.IsStarterOnboardingPlanID(koi.ID(obj)) {
				hasNonStarter = true
				break
			}
		}
	}
	if !hasNonStarter {
		return items
	}
	realOnly := make([]map[string]any, 0, len(items))
	for _, obj := range items {
		if !whatsnext.IsStarterOnboardingPlanID(koi.ID(obj)) {
			realOnly = append(realOnly, obj)
		}
	}
	return realOnly
}

func selectBestWhatsNextPlan(ctx context.Context, sp workflowStorage, candidates []map[string]any, personaIDs []string) (string, *whatsNextPriorityPlan, []whatsNextPriorityPlan) {
	var bestPlan map[string]any
	bestScore := -1
	var activePlans []whatsNextPriorityPlan

	for _, obj := range candidates {
		id := koi.ID(obj)
		if id == emptyValue || id == "" {
			continue
		}

		_, pSumm := summarizePriorityPlan(obj)
		if pSumm != nil {
			activePlans = append(activePlans, *pSumm)
		}

		st := koi.Status(obj)
		score := countOpenLinkedBLIs(ctx, sp, id, personaIDs)
		score += cliPlanExecutionStatusBonus(st)
		score += objects.PlanSeatedPersonaBonus(personaIDs, obj)
		if koi.IsKind(obj, objects.KindPriorityPlan) {
			score += 1_000_000
		}
		score -= cliActiveOrderPenalty(obj)
		if score > bestScore {
			bestScore = score
			bestPlan = obj
		}
	}

	bestPlan = whatsnext.SelectBestCandidatePlan(bestPlan, bestScore, candidates)
	pID, pSumm := summarizePriorityPlan(bestPlan)
	return pID, pSumm, activePlans
}

// planHasWork returns true if the plan has at least one linked BLI.
func planHasWork(ctx context.Context, sp workflowStorage, planID string) bool {
	return countLinkedBLIs(ctx, sp, planID) > 0
}

// countLinkedBLIs returns the number of BLIs linked to a plan.
// Falls back to client-side filtering if the storage filter returns empty.
func countLinkedBLIs(ctx context.Context, sp workflowStorage, planID string) int {
	res, err := listWorkflowObjects(ctx, sp, storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		StatusNot(objects.ObjectStatusArchived).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyStatus).
		Build())
	if err == nil {
		return len(res.Objects)
	}
	return 0
}

// preferSeatedPlansWithOpenWork drops hollow matches when the seated persona has
// fuel on another candidate (shared in_progress umbrellas must not steal a
// persona-bound column). Unfiltered TPM views keep every candidate.
func preferSeatedPlansWithOpenWork(ctx context.Context, sp workflowStorage, candidates []map[string]any, personaIDs []string) []map[string]any {
	if len(personaIDs) == 0 || len(candidates) == 0 {
		return candidates
	}
	var fueled []map[string]any
	for _, obj := range candidates {
		id := koi.ID(obj)
		if id != emptyValue && id != "" && countOpenLinkedBLIs(ctx, sp, id, personaIDs) > 0 {
			fueled = append(fueled, obj)
		}
	}
	if len(fueled) == 0 {
		return candidates
	}
	return fueled
}

// countOpenLinkedBLIs counts non-terminal BLIs linked to a plan (child-owned membership).
// personaIDs filters BLIs the same way plan selection does (unassigned stays eligible).
func countOpenLinkedBLIs(ctx context.Context, sp workflowStorage, planID string, personaIDs []string) int {
	countOpen := func(objs []map[string]any) int {
		now := time.Now().UTC()
		n := 0
		for _, o := range objs {
			ref := koi.GetString(o, objects.FieldKeyPriorityPlanRef)
			if ref != planID {
				continue
			}
			if agentfeed.ObjectHasLiveWait(o, now) {
				continue
			}
			st := koi.Status(o)
			if !objects.BacklogCountsAsOpenWork(st) {
				continue
			}
			if !hasPersonaMatch(o, personaIDs) {
				continue
			}
			if len(personaIDs) > 0 {
				if !objects.BacklogCountsAsExecutionFuel(st) {
					continue
				}
			} else if !objects.BacklogCountsAsOpenWork(st) {
				continue
			}
			n++
		}
		return n
	}
	res, err := listWorkflowObjects(ctx, sp, storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		StatusNotIn(objects.ObjectStatusComplete, objects.ObjectStatusArchived).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPersonaRefs).
		Build())
	if err == nil {
		return countOpen(res.Objects)
	}
	return 0
}

func cliPlanExecutionStatusBonus(st string) int {
	return objects.PlanWhatsNextStatusBonus(objects.KindPriorityPlan, st)
}

// cliActiveOrderPenalty: lower active_order ranks higher; unset is lowest for active plans.
// execution_locked (in_progress) ≡ top-of-stack (penalty 0) even when shockwave cleared active_order.
func cliActiveOrderPenalty(obj map[string]any) int {
	return objects.PlanActiveOrderPenalty(objects.KindPriorityPlan, obj)
}

func summarizePriorityPlan(obj map[string]any) (string, *whatsNextPriorityPlan) {
	id := koi.ID(obj)
	if id == emptyValue || id == "" {
		return "", nil
	}
	title := koi.Title(obj)
	st := koi.Status(obj)
	return id, &whatsNextPriorityPlan{ID: id, Title: title, Status: st, Shaped: priorityPlanLooksShaped(obj)}
}

func priorityPlanLooksShaped(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	if !objects.PlanHasWrittenIdentity(obj) || !objects.PlanHasWorkstreamLane(obj) {
		return false
	}
	return len(koi.GetStringSlice(obj, objects.FieldKeyPersonaRefs)) > 0
}

func countBacklogByStatus(ctx context.Context, sp workflowStorage, planID string, personaIDs []string) map[string]int {
	out := map[string]int{}
	res, err := listWorkflowObjects(ctx, sp, storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		StatusNot(objects.ObjectStatusArchived).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef, objects.FieldKeyPersonaRefs).
		Build())
	if err != nil || len(res.Objects) == 0 {
		return out
	}

	blocked, blockerIDs := openBlockerAffectedBacklog(ctx, sp, planID)
	if len(blockerIDs) == 0 {
		blocked = map[string]struct{}{}
	}
	now := time.Now().UTC()
	for _, o := range res.Objects {
		if !hasPersonaMatch(o, personaIDs) {
			continue
		}
		if agentfeed.ObjectHasLiveWait(o, now) {
			continue
		}
		st := koi.Status(o)
		if st == emptyValue || st == "" {
			st = "unknown"
		}
		if st == objects.ObjectStatusPlanned {
			if _, isBlocked := blocked[koi.ID(o)]; isBlocked {
				continue
			}
		}
		out[st]++
	}
	return out
}

// resolveWhatsNextPersonaIDs prefers --persona-id, then peer_seats[agent-id], then
// the process security-context personas. Seat binding must win over the caller
// identity so `whats-next --agent-id <peer>` is that peer's column.
func resolveWhatsNextPersonaIDs(ctx context.Context, sp workflowStorage, projectRoot, personaFlag, agentID string) []string {
	if strings.TrimSpace(personaFlag) != "" {
		return []string{strings.TrimSpace(personaFlag)}
	}
	if ref := agentfeed.SeatPersonaRef(projectRoot, agentID); ref != "" {
		return []string{ref}
	}
	return getAgentPersonaIDs(ctx, sp, "")
}

// planPersonaFilter keeps seated persona filters for worker seats. Operator/TPM
// seats (or no --agent-id) still drop the filter so hunger compiles the Gantt lead.
func planPersonaFilter(ctx context.Context, sp workflowStorage, projectRoot, agentID string, personaIDs []string) []string {
	if strings.TrimSpace(agentID) != "" && !whatsnext.IsTPMProcessAdminSeatIn(projectRoot, agentID) {
		return personaIDs
	}
	return leadColumnPersonaIDs(ctx, sp, personaIDs)
}

func getAgentPersonaIDs(ctx context.Context, sp workflowStorage, explicitPersonaID string) []string {
	return whatsnext.GetAgentPersonaIDs(ctx, sp, explicitPersonaID)
}

// leadColumnPersonaIDs drops plan/BLI persona filters for operator/TPM seats so
// hunger compiles from the lead Gantt. Evaluate still uses the original IDs.
func leadColumnPersonaIDs(ctx context.Context, sp workflowStorage, personaIDs []string) []string {
	if len(personaIDs) == 0 || sp == nil {
		return personaIDs
	}
	secCtx := pkgctx.GetSecurityContext(ctx)
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	for _, id := range personaIDs {
		obj, err := sp.Read(ctx, secCtx, id)
		if err != nil || obj == nil {
			continue
		}
		role := koi.GetString(obj, objects.FieldKeyRole)
		if objects.PersonaSeesLeadGantt(role) {
			return nil
		}
	}
	return personaIDs
}

func hasPersonaMatch(obj map[string]any, personaIDs []string) bool {
	if len(personaIDs) == 0 {
		return true // no filtering
	}
	refs := koi.GetStringSlice(obj, objects.FieldKeyPersonaRefs)
	if refs == nil {
		// Unassigned stays eligible (same contract as pkg/workflow/whatsnext).
		return true
	}
	if len(refs) == 0 {
		return true
	}
	for _, r := range refs {
		for _, pid := range personaIDs {
			if strings.EqualFold(r, pid) {
				return true
			}
		}
	}
	return false
}

func listActiveOrPausedConvergenceSessions(ctx context.Context, sp workflowStorage) []whatsNextCVSRow {
	res, err := listWorkflowObjects(ctx, sp, storage.DefaultQueryFactory.
		Builder(objects.KindConvergenceSession).
		StatusIn("active", "paused").
		IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyCurrentPhase, objects.FieldKeyStatus).
		Build())
	if err != nil {
		return nil
	}
	var rows []whatsNextCVSRow
	for _, obj := range res.Objects {
		id := koi.ID(obj)
		if id == emptyValue || id == "" {
			continue
		}
		st := koi.Status(obj)
		title := koi.Title(obj)
		phase := koi.GetString(obj, objects.FieldKeyCurrentPhase)
		rows = append(rows, whatsNextCVSRow{
			ID: id, Title: title, CurrentPhase: phase, Status: st,
		})
	}
	return rows
}

func pickDefaultMeasureSessionID(rows []whatsNextCVSRow) string {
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

func runSchedulerConvergenceMeasureJSON(projectRoot, sessionID string) (map[string]any, error) {
	return whatsnext.RunSchedulerConvergenceMeasureJSON(projectRoot, sessionID)
}

// compressWhatsNextMeasure reduces scheduler convergence measure JSON to a small agent-facing map.
func compressWhatsNextMeasure(m map[string]any) map[string]any {
	return whatsnext.CompressWhatsNextMeasure(m)
}
