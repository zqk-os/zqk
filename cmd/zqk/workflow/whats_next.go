package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/tpm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const whatsNextSchema = "zqk_whats_next_v1"

const measureSubprocessTimeout = 120 * time.Second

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
	lite, _ := whatsnext.GetOrRecoverPayload(ctx, sp, projectRoot, whatsnext.DefaultStalenessTolerance)

	// Auto-invalidation check: Inspect candidate plan status in CAS / index.
	// If cached plan is complete, archived, or no longer exists, automatically trigger sync-sweep.
	var candidatePlanID string
	var candidatePlanStatus string
	explicit := strings.TrimSpace(priFlag)
	if explicit != emptyValue {
		candidatePlanID = explicit
		if lite != nil {
			if lite.LeadPlan != nil && lite.LeadPlan.ID == explicit {
				candidatePlanStatus = lite.LeadPlan.Status
			} else {
				for _, p := range lite.ActivePlans {
					if p.ID == explicit {
						candidatePlanStatus = p.Status
						break
					}
				}
			}
		}
	} else if lite != nil {
		if lite.LeadPlan != nil && strings.TrimSpace(lite.LeadPlan.ID) != "" {
			candidatePlanID = lite.LeadPlan.ID
			candidatePlanStatus = lite.LeadPlan.Status
		} else if len(lite.ActivePlans) > 0 {
			candidatePlanID = lite.ActivePlans[0].ID
			candidatePlanStatus = lite.ActivePlans[0].Status
		}
	}

	if candidatePlanID != "" {
		isStale := whatsnext.IsPlanStatusCompleted(candidatePlanStatus)
		if !isStale && sp != nil {
			isStale = whatsnext.IsCachedPlanStale(ctx, sp, &whatsnext.WhatsNextPriorityPlan{
				ID:     candidatePlanID,
				Status: candidatePlanStatus,
			})
		}
		if isStale && sp != nil {
			return runWhatsNextSyncSweep(cmd, args, proc, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag, skipMeasure)
		}
	} else if lite != nil && (lite.LeadPlan == nil || lite.Stale) && sp != nil {
		// If cache has no active plans or is stale/recovering, check if plans exist in storage
		personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
		columnIDs := planPersonaFilter(ctx, sp, projectRoot, agentIDFlag, personaIDs)
		_, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, columnIDs)
		if summ == nil && len(columnIDs) > 0 {
			_, summ, _ = resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
		}
		if summ != nil {
			return runWhatsNextSyncSweep(cmd, args, proc, projectRoot, priFlag, cvsFlag, personaFlag, agentIDFlag, skipMeasure)
		}
	}

	if lite != nil {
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

		if explicit != emptyValue {
			var matched *whatsNextPriorityPlan
			if lite.LeadPlan != nil && lite.LeadPlan.ID == explicit && strings.TrimSpace(lite.LeadPlan.Title) != "" {
				matched = &whatsNextPriorityPlan{
					ID:     lite.LeadPlan.ID,
					Title:  lite.LeadPlan.Title,
					Status: lite.LeadPlan.Status,
				}
			} else {
				for _, p := range lite.ActivePlans {
					if p.ID == explicit && strings.TrimSpace(p.Title) != "" {
						matched = &whatsNextPriorityPlan{
							ID:     p.ID,
							Title:  p.Title,
							Status: p.Status,
						}
						break
					}
				}
			}
			if matched != nil {
				out.PriorityPlan = matched
			} else if sp != nil {
				_, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
				if summ != nil {
					out.PriorityPlan = summ
				} else {
					out.PriorityPlan = &whatsNextPriorityPlan{ID: explicit}
				}
			} else {
				out.PriorityPlan = &whatsNextPriorityPlan{ID: explicit}
			}
		} else if lite.LeadPlan != nil && strings.TrimSpace(lite.LeadPlan.Title) != "" && !whatsnext.IsPlanStatusCompleted(lite.LeadPlan.Status) {
			out.PriorityPlan = &whatsNextPriorityPlan{
				ID:     lite.LeadPlan.ID,
				Title:  lite.LeadPlan.Title,
				Status: lite.LeadPlan.Status,
			}
		} else if len(out.ActivePlans) > 0 {
			p := out.ActivePlans[0]
			out.PriorityPlan = &whatsNextPriorityPlan{
				ID:     p.ID,
				Title:  p.Title,
				Status: p.Status,
			}
		} else if sp != nil {
			personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)
			columnIDs := planPersonaFilter(ctx, sp, projectRoot, agentIDFlag, personaIDs)
			_, summ, act := resolvePriorityPlanForWhatsNext(ctx, sp, explicit, columnIDs)
			if summ == nil && len(columnIDs) > 0 {
				_, summ, act = resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
			}
			if summ != nil {
				out.PriorityPlan = summ
				out.ActivePlans = act
			}
		}

		if out.PriorityPlan == nil && len(lite.Plans) > 0 {
			leadNode, _ := whatsnext.EvaluatePhiLead(lite.Plans, nil)
			if leadNode != nil && strings.TrimSpace(leadNode.Title) != "" && !whatsnext.IsPlanStatusCompleted(leadNode.Status) {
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

		if out.PriorityPlan != nil {
			if counts, ok := lite.BacklogCountsByPlan[out.PriorityPlan.ID]; ok && len(counts) > 0 {
				out.BacklogCountsByStatus = counts
			} else if sp != nil {
				out.BacklogCountsByStatus = countBacklogByStatus(ctx, sp, out.PriorityPlan.ID, nil)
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
			totalWork := out.BacklogCountsByStatus["in_progress"] + out.BacklogCountsByStatus["verifying"] + out.BacklogCountsByStatus["planned"] + out.BacklogCountsByStatus["blocked"] + out.BacklogCountsByStatus["validated"] + out.BacklogCountsByStatus["exploring"]
			if totalWork == 0 && out.BacklogCountsByStatus["completed"] > 0 {
				out.AgentInstruction = "shutdown"
			} else if out.BacklogCountsByStatus["in_progress"] > 0 {
				out.AgentInstruction = "continue"
			} else if out.BacklogCountsByStatus["verifying"] > 0 {
				out.AgentInstruction = "execute_tests"
			} else if totalWork == 0 {
				out.AgentInstruction = "shutdown"
			} else {
				out.AgentInstruction = "continue"
			}
		}

		for _, row := range lite.ConvergenceSessions {
			out.ConvergenceSessionsActive = append(out.ConvergenceSessionsActive, whatsNextCVSRow{
				ID:           row.ID,
				Title:        row.Title,
				CurrentPhase: row.CurrentPhase,
				Status:       row.Status,
			})
		}
	}

	applyWhatsNextTelemetrySignals(&out, projectRoot)

	secCtx := pkgctx.GetSecurityContext(ctx)
	personaIDs := resolveWhatsNextPersonaIDs(ctx, sp, projectRoot, personaFlag, agentIDFlag)

	var activeTask map[string]any
	if lite != nil && len(lite.ActiveTasksByAssignee) > 0 {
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
		if matchedNode != nil {
			activeTask = map[string]any{
				objects.FieldKeyID:     matchedNode.ID,
				objects.FieldKeyStatus: matchedNode.Status,
				objects.FieldKeyTitle:  matchedNode.Title,
			}
		}
	}

	if activeTask == nil && secCtx != nil && secCtx.AccountID == objects.DefaultSystemAccountID {
		out.AgentInstruction = whatsnext.SelectCAPInstruction(projectRoot, out.BacklogCountsByStatus)
	}

	out.Correspondence = buildWhatsNextCorrespondence(projectRoot, strings.TrimSpace(agentIDFlag), strings.TrimSpace(personaFlag), personaIDs, activeTask)

	amb := whatsnext.LoadKernelAmbience(projectRoot)
	primaryPlanID := ""
	if out.PriorityPlan != nil {
		primaryPlanID = out.PriorityPlan.ID
	}
	enrichWhatsNextKernelAmbience(ctx, sp, &amb, primaryPlanID, out.ActivePlans)
	finalizeWhatsNextAmbienceAndDrive(&out, &amb, ctx, sp, projectRoot, personaFlag, agentIDFlag, personaIDs)

	applyWhatsNextStrategicReplenishment(ctx, sp, projectRoot, &out, lite)

	cvsID := strings.TrimSpace(cvsFlag)
	if skipMeasure {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "--skip-measure"
	} else if cvsID != emptyValue {
		out.MeasureSessionID = &cvsID
		raw, err := runSchedulerConvergenceMeasureJSON(projectRoot, cvsID)
		if err != nil {
			out.MeasureCompressed = nil
			out.MeasureError = err.Error()
		} else {
			out.MeasureCompressed = compressWhatsNextMeasure(raw)
		}
	} else if len(out.ConvergenceSessionsActive) == 0 {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "no --session-id and no active/paused convergence_session"
	} else {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "zero-cost hot path (use --session-id or --sync-sweep to measure)"
	}

	return renderWhatsNextOutput(cmd, projectRoot, out)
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

		totalWork := out.BacklogCountsByStatus["in_progress"] + out.BacklogCountsByStatus["verifying"] + out.BacklogCountsByStatus["planned"] + out.BacklogCountsByStatus["blocked"] + out.BacklogCountsByStatus["validated"] + out.BacklogCountsByStatus["exploring"]
		if totalWork == 0 && out.BacklogCountsByStatus["completed"] > 0 {
			out.AgentInstruction = "shutdown"
		} else if out.BacklogCountsByStatus["in_progress"] > 0 {
			out.AgentInstruction = "continue"
		} else if out.BacklogCountsByStatus["verifying"] > 0 {
			out.AgentInstruction = "execute_tests"
		} else if totalWork == 0 {
			out.AgentInstruction = "shutdown"
		}
		if planSumm != nil {
			out.PackagingCue = whatsnext.PriorityPlanPackagingCue(planSumm.ID, planSumm.Title, planSumm.Status, out.BacklogCountsByStatus)
		}
	}

	secCtx := pkgctx.GetSecurityContext(ctx)
	rows := listActiveOrPausedConvergenceSessions(ctx, sp)
	out.ConvergenceSessionsActive = rows

	var taskPrompt string
	var activeTask map[string]any
	if secCtx != nil && (len(personaIDs) > 0 || secCtx.AccountID != "") {
		listRes, err := sp.List(ctx, secCtx, pkgctx.NewStorageContext(), storage.DefaultQueryFactory.
			Builder(objects.KindAgentTask).
			StatusIn(objects.ObjectStatusInProgress, objects.ObjectStatusProposed).
			Build())
		if err == nil {
			var bestProposed map[string]any
			for _, obj := range listRes.Objects {
				status := koi.Status(obj)
				if status != objects.ObjectStatusInProgress && status != objects.ObjectStatusProposed {
					continue
				}
				assignee := koi.GetString(obj, objects.FieldKeyAssigneePersonaRef)
				matches := false
				if assignee == secCtx.AccountID && secCtx.AccountID != "" {
					matches = true
				} else {
					for _, pid := range personaIDs {
						if assignee == pid {
							matches = true
							break
						}
					}
				}
				if !matches {
					continue
				}
				// Prefer in_progress over proposed so READY claims cannot ignore open work.
				if status == objects.ObjectStatusInProgress {
					activeTask = obj
					break
				}
				if bestProposed == nil {
					bestProposed = obj
				}
			}
			if activeTask == nil {
				activeTask = bestProposed
			}
		}
	}

	if activeTask != nil {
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
					cmd := koi.GetString(step, objects.FieldKeyCommand)
					stepsStr.WriteString(fmt.Sprintf("- **%s** [%s]: %s\n", title, status, desc))
					if cmd != "" {
						stepsStr.WriteString(fmt.Sprintf("  Command: `%s`\n", cmd))
					}
				}
			}
		}

		taskTitle := koi.Title(activeTask)
		taskDesc := koi.GetString(activeTask, objects.FieldKeyDescription)
		targetAgent := koi.GetString(activeTask, objects.FieldKeyAssigneePersonaRef)

		var sessionIDStr string
		if len(rows) > 0 {
			sessionIDStr = rows[0].ID
		}

		if agentprompt.IsTaskEnvelope(taskDesc) {
			taskPrompt = taskDesc
		} else {
			taskOpts := agentprompt.TaskPromptOptions{
				PlanTitle:     planTitle,
				PlanID:        planRef,
				SessionID:     sessionIDStr,
				TargetAgent:   targetAgent,
				PersonaID:     targetAgent,
				Capability:    "native_execution",
				TaskTitle:     taskTitle,
				TaskContext:   taskDesc,
				ValidationDSL: stepsStr.String(),
				IncludeTDD:    true,
			}
			if promptData, err := agentprompt.BuildTaskPrompt(ctx, sp, secCtx, projectRoot, taskOpts); err == nil {
				taskPrompt = promptData
			}
		}
	}

	if taskPrompt != "" {
		out.AgentInstruction = taskPrompt
	} else if secCtx != nil && secCtx.AccountID == objects.DefaultSystemAccountID {
		out.AgentInstruction = whatsnext.SelectCAPInstruction(projectRoot, out.BacklogCountsByStatus)
	} else if out.AgentInstruction == "continue" || out.AgentInstruction == "" {
		if promptData, err := agentprompt.BuildOnboardingPrompt(ctx, sp, 3000); err == nil {
			out.AgentInstruction = promptData
		} else {
			out.AgentInstruction = "continue" // fallback
		}
	}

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

	if skipMeasure {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "--skip-measure"
	} else if cvsID == emptyValue {
		out.MeasureCompressed = nil
		out.MeasureSkipReason = "no --session-id and no active/paused convergence_session"
	} else {
		raw, err := runSchedulerConvergenceMeasureJSON(projectRoot, cvsID)
		if err != nil {
			out.MeasureCompressed = nil
			out.MeasureError = err.Error()
		} else {
			out.MeasureCompressed = compressWhatsNextMeasure(raw)
		}
	}

	applyWhatsNextTelemetrySignals(&out, projectRoot)

	out.Correspondence = buildWhatsNextCorrespondence(projectRoot, strings.TrimSpace(agentIDFlag), strings.TrimSpace(personaFlag), personaIDs, activeTask)

	amb := whatsnext.LoadKernelAmbience(projectRoot)
	enrichWhatsNextKernelAmbience(ctx, sp, &amb, planID, activePlans)
	finalizeWhatsNextAmbienceAndDrive(&out, &amb, ctx, sp, projectRoot, personaFlag, agentIDFlag, personaIDs)

	// Evaluate Strategic Readiness and Anticipatory Runway Watermark (delta_runway <= 1)
	applyWhatsNextStrategicReplenishment(ctx, sp, projectRoot, &out, nil)

	// Materialized View: Synchronously rebuild and persist zero-cost projection
	rebuildView := whatsnext.NewWhatsNextMaterializedView(projectRoot)
	if err := rebuildView.ScanFromStorageWithSecurity(ctx, sp, secCtx); err == nil {
		_ = rebuildView.SaveToLiteFile()
		out.MaterializedViewStale = false
		out.MaterializedViewRecovering = false
		out.MaterializedViewDegradedReason = ""
	} else if lite, _ := whatsnext.GetOrRecoverPayload(ctx, sp, projectRoot, whatsnext.DefaultStalenessTolerance); lite != nil {
		out.MaterializedViewStale = lite.Stale
		out.MaterializedViewRecovering = lite.Recovering
		out.MaterializedViewDegradedReason = lite.DegradedReason
	}

	return renderWhatsNextOutput(cmd, projectRoot, out)
}

func renderWhatsNextOutput(cmd *cobra.Command, projectRoot string, out whatsNextOut) error {
	enrichWhatsNextRemedies(cmd, projectRoot, &out)

	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL:
		return cli.FormatOutput(cmd, out)
	case cli.FormatYAML:
		return cli.FormatOutput(cmd, out)
	default:
		return writeWhatsNextTable(cmd, out)
	}
}

func enrichWhatsNextKernelAmbience(ctx context.Context, sp storage.ObjectStorageProvider, amb *whatsnext.KernelAmbience, primaryPlanID string, activePlans []whatsNextPriorityPlan) {
	if amb == nil || sp == nil {
		return
	}
	var ambientPlanIDs []string
	for _, p := range activePlans {
		if p.ID != "" {
			ambientPlanIDs = append(ambientPlanIDs, p.ID)
		}
	}
	whatsnext.EnrichKernelAmbienceWithWorkflows(ctx, sp, amb, primaryPlanID, ambientPlanIDs)
	whatsnext.EnrichKernelAmbienceWithStaleTasks(ctx, sp, amb, time.Now().UTC())
}

func applyWhatsNextStrategicReplenishment(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string, out *whatsNextOut, lite *whatsnext.WhatsNextLitePayload) {
	if out == nil {
		return
	}
	if sp != nil {
		if snap, candidates, err := tpm.EvaluateAndReplenishRunway(ctx, sp, projectRoot); err == nil && snap != nil {
			out.RunwayDepth = snap.RunwayDepth
			if snap.IsRunwayDepleted && len(candidates) > 0 {
				top := candidates[0]
				out.StrategicReplenishmentCue = fmt.Sprintf("Watermark delta_runway <= 1 (depth=%d). %d candidate bundle(s) ready for staging. Lead: %s [%s] (%d requirements)", snap.RunwayDepth, len(candidates), top.Title, top.Domain, len(top.RequirementIDs))
			}
			return
		}
	}
	if lite != nil {
		out.RunwayDepth = lite.RunwayDepth
	}
}

func finalizeWhatsNextAmbienceAndDrive(out *whatsNextOut, amb *whatsnext.KernelAmbience, ctx context.Context, sp workflowStorage, projectRoot, personaFlag, agentIDFlag string, personaIDs []string) {
	applyWhatsNextAmbienceAndSeat(out, amb, projectRoot, agentIDFlag)
	compileWhatsNextDrive(out, ctx, sp, strings.TrimSpace(personaFlag), personaIDs)
	appendMissingBuiltinsSyncHint(ctx, sp, projectRoot, out)
	out.AgentInstruction = whatsnext.ApplyFillToInstruction(out.AgentInstruction, out.FillItem)
}

func appendMissingBuiltinsSyncHint(ctx context.Context, sp workflowStorage, projectRoot string, out *whatsNextOut) {
	if out == nil || sp == nil || strings.TrimSpace(projectRoot) == emptyValue {
		return
	}
	processInfo, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProcessDir))
	if err != nil || !processInfo.IsDir() {
		return
	}

	sec := pkgctx.GetSecurityContext(ctx)
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}

	requiredPolicies := []string{
		interactionpolicy.PolicyCAPProductAlignment,
		interactionpolicy.PolicyTPMTracePipeline,
		interactionpolicy.PolicyTPMGroomAhead,
		interactionpolicy.PolicyTPMProcessAdmin,
	}
	missingPolicies := 0
	for _, polID := range requiredPolicies {
		if obj, rerr := sp.Read(ctx, sec, polID); rerr != nil || obj == nil {
			missingPolicies++
		}
	}

	missingPrompts := 0
	if obj, rerr := sp.Read(ctx, sec, agentprompt.CapStagePreambleTemplateID); rerr != nil || obj == nil {
		missingPrompts++
	}

	specsMissing := false
	if st, serr := fileutil.Stat(filepath.Join(projectRoot, paths.ProcessInternalDir)); serr != nil || !st.IsDir() {
		specsMissing = true
	}

	var parts []string
	if missingPolicies > 0 {
		parts = append(parts, fmt.Sprintf("%d built-in policy object(s)", missingPolicies))
	}
	if missingPrompts > 0 {
		parts = append(parts, fmt.Sprintf("%d built-in prompt template(s)", missingPrompts))
	}
	if specsMissing {
		parts = append(parts, "built-in specs")
	}
	if len(parts) == 0 {
		return
	}

	syncCmd := paths.CLIUsage("sync", "all")
	hint := fmt.Sprintf("Missing built-in kernel objects (%s): run '%s' to backfill missing built-in policies, prompt templates, and specs", strings.Join(parts, ", "), syncCmd)
	for _, existing := range out.RemedyRecipes {
		if existing == hint {
			return
		}
	}
	out.RemedyRecipes = append(out.RemedyRecipes, hint)
}

func applyWhatsNextAmbienceAndSeat(out *whatsNextOut, amb *whatsnext.KernelAmbience, projectRoot, agentIDFlag string) {
	hint := ""
	if out.Correspondence != nil {
		hint = out.Correspondence.NextActionHint
	}
	if amb != nil {
		amb.NoActivePlan = out.PriorityPlan == nil
	}
	whatsnext.ApplySeatOperatingModeIn(amb, projectRoot, strings.TrimSpace(agentIDFlag), hint)
	out.KernelAmbience = amb
	out.AgentInstruction = whatsnext.PrependStewardProjectionForSeat(out.AgentInstruction, amb.StewardFocus, amb.SeatMode)
}

func initWhatsNextContext(proc *cli.Processor) (context.Context, storage.ObjectStorageProvider, whatsNextOut) {
	return proc.OperationContext(), proc.Storage(), whatsNextOut{
		Schema:                whatsNextSchema,
		BacklogCountsByStatus: map[string]int{},
	}
}

func getObserverTips() []string {
	return observerpkg.ReadCachedTips(zqkenv.ProjectRoot().Get())
}

func applySearchComplianceSignal(out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	sig := whatsnext.EvaluateSearchCompliance(projectRoot)
	if sig == nil {
		return
	}
	out.SearchCompliance = sig
	if sig.SteeringCue != "" {
		out.ObserverTips = append(out.ObserverTips, sig.SteeringCue)
	}
}

func applyWhatsNextTelemetrySignals(out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	out.ObserverTips = getObserverTips()
	applySearchComplianceSignal(out, projectRoot)
	applyLLMSpendSummary(out, projectRoot)
	applyStreamAdvisories(out, projectRoot)
	out.ObserverTips = whatsnext.AppendGlossaryDiscoveryTip(out.ObserverTips)
}

func applyStreamAdvisories(out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	if advisories := whatsnext.EvaluateStreamAdvisories(projectRoot); len(advisories) > 0 {
		out.StreamAdvisories = advisories
	}
}

func applyLLMSpendSummary(out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	if spend := whatsnext.EvaluateLLMSpend(projectRoot); spend != nil {
		out.LLMSpend = spend
	}
}

func resolvePriorityPlanForWhatsNext(ctx context.Context, sp workflowStorage, explicit string, personaIDs []string) (planID string, summ *whatsNextPriorityPlan, activePlans []whatsNextPriorityPlan) {
	secCtx, storageCtx := resolveWorkflowContexts(ctx)

	// 1. Explicit plan request always wins — no work check needed.
	if explicit != emptyValue {
		obj, err := sp.Read(ctx, secCtx, explicit)
		if err == nil && obj != nil && hasPersonaMatch(obj, personaIDs) {
			pID, pSumm := summarizePriorityPlan(obj)
			return pID, pSumm, nil
		}
		res, lerr := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			ById(objects.KindPriorityPlan, explicit).
			Limit(1).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
			Build())
		if lerr != nil || len(res.Objects) == 0 {
			res, lerr = sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
				ById(objects.KindStrategicPlan, explicit).
				Limit(1).
				IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
				Build())
		}
		if lerr == nil && len(res.Objects) > 0 {
			if hasPersonaMatch(res.Objects[0], personaIDs) {
				pID, pSumm := summarizePriorityPlan(res.Objects[0])
				return pID, pSumm, nil
			}
		}
	}

	// 2. Collect all candidate plans (execution + grooming next-columns).
	// Must stay in sync with pkg/workflow/whatsnext (PlanWhatsNextCandidateStatuses).
	var candidates []map[string]any
	for _, st := range objects.PlanWhatsNextCandidateStatuses() {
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

	hasNonStarter := explicit == emptyValue && whatsnext.HasNonStarterStrategicObjects(ctx, sp)
	filterStarter := func(items []map[string]any) []map[string]any {
		if explicit != emptyValue {
			return items
		}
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
	candidates = filterStarter(candidates)

	// Also try a broad list in case status filtering missed some (excluding terminal/archived)
	if len(candidates) == 0 {
		for _, kind := range []string{objects.KindPriorityPlan, objects.KindStrategicPlan} {
			res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
				Builder(kind).
				StatusNotIn(objects.ObjectStatusComplete, objects.ObjectStatusArchived, "cancelled").
				IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyActiveOrder, objects.FieldKeyPersonaRefs).
				Build())
			if err == nil {
				for _, obj := range res.Objects {
					st := strings.ToLower(strings.TrimSpace(koi.Status(obj)))
					if (objects.PlanStatusEligibleForWhatsNext(objects.KindPriorityPlan, st) || st == objects.ObjectStatusPlanned || st == objects.ObjectStatusOriginated || st == "draft" || st == "proposed") && hasPersonaMatch(obj, personaIDs) {
						candidates = append(candidates, obj)
					}
				}
			}
		}
		candidates = filterStarter(candidates)
	}

	if len(candidates) == 0 {
		if len(personaIDs) > 0 {
			return resolvePriorityPlanForWhatsNext(ctx, sp, explicit, nil)
		}
		return "", nil, nil
	}

	candidates = preferSeatedPlansWithOpenWork(ctx, sp, candidates, personaIDs)

	// 4. Score: in_progress ≫ active ≫ paused; open (non-terminal) BLIs; lower active_order wins.
	var bestPlan map[string]any
	bestScore := -1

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
		n := 0
		for _, o := range objs {
			ref := koi.GetString(o, objects.FieldKeyPriorityPlanRef)
			if ref != planID {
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

	for _, o := range res.Objects {
		if !hasPersonaMatch(o, personaIDs) {
			continue
		}
		st := koi.Status(o)
		if st == emptyValue || st == "" {
			st = "unknown"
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

func enrichWhatsNextRemedies(cmd *cobra.Command, projectRoot string, out *whatsNextOut) {
	if projectRoot == emptyValue || out == nil {
		return
	}
	autoRemedy, _ := cmd.Flags().GetBool("auto-remedy")
	if out.KernelAmbience != nil && len(out.KernelAmbience.RemedyRecipes) > 0 && !autoRemedy {
		out.RemedyRecipes = append(out.RemedyRecipes, out.KernelAmbience.RemedyRecipes...)
		return
	}
	engine := pkgsystem.NewDiagnosticsRemedyEngine(projectRoot)
	plans, err := engine.Diagnose(context.Background(), nil)
	if err != nil || len(plans) == 0 {
		return
	}
	for _, p := range plans {
		if p.Command != "" {
			out.RemedyRecipes = append(out.RemedyRecipes, fmt.Sprintf("%s: %s (run: %s)", p.Title, p.Description, p.Command))
		} else {
			out.RemedyRecipes = append(out.RemedyRecipes, fmt.Sprintf("%s: %s", p.Title, p.Description))
		}
	}
	if autoRemedy {
		rep, err := engine.Apply(context.Background(), plans)
		if err == nil {
			out.RemedyReport = rep
		}
	}
}

func writeWhatsNextTable(cmd *cobra.Command, out whatsNextOut) error {
	return cli.WriteOutput(cmd, []byte(formatWhatsNextTable(out)))
}

func formatWhatsNextLLMSpendLine(s *whatsnext.LLMSpendSummary) string {
	if s == nil {
		return ""
	}
	window := strings.TrimSpace(s.Window)
	if window == "" {
		window = "24h"
	}
	runWord := "runs"
	if s.Runs == 1 {
		runWord = "run"
	}
	errPart := ""
	if s.ErrorRuns > 0 {
		errWord := "errors"
		if s.ErrorRuns == 1 {
			errWord = "error"
		}
		errPart = fmt.Sprintf(" (%d %s)", s.ErrorRuns, errWord)
	}
	modelPart := ""
	if strings.TrimSpace(s.TopModel) != "" {
		modelPart = fmt.Sprintf(", top model: %s", strings.TrimSpace(s.TopModel))
	}
	usageHint := paths.CLIUsage("agent", "usage", "--since", window)
	return fmt.Sprintf("\nLLM Spend (%s): $%.4f across %d %s%s, %d tokens%s (see: %s)\n",
		window,
		s.TotalCostUSD,
		s.Runs,
		runWord,
		errPart,
		s.TotalTokens,
		modelPart,
		usageHint,
	)
}

func formatWhatsNextTable(out whatsNextOut) string {
	var b strings.Builder
	b.WriteString("Workflow whats-next (composite)\n")
	b.WriteString("=================================\n")
	b.WriteString("Schema: " + out.Schema + "\n")
	if out.PriorityPlan != nil {
		fmt.Fprintf(&b, "Priority plan: %s (%s) [%s]\n", out.PriorityPlan.Title, out.PriorityPlan.ID, out.PriorityPlan.Status)
	} else {
		b.WriteString("Priority plan: (none resolved)\n")
	}
	if out.PackagingCue != emptyValue {
		fmt.Fprintf(&b, "Packaging cue: %s\n", out.PackagingCue)
	}
	if out.StrategicReplenishmentCue != emptyValue {
		fmt.Fprintf(&b, "Strategic replenishment (anticipatory runway <= 1):\n  %s\n", out.StrategicReplenishmentCue)
	}
	if out.MaterializedViewRecovering || out.MaterializedViewStale {
		fmt.Fprintf(&b, "Materialized view: recovering (%s)\n", out.MaterializedViewDegradedReason)
	}
	if len(out.BacklogCountsByStatus) > 0 {
		b.WriteString("Backlog counts by status:\n")
		for st, n := range out.BacklogCountsByStatus {
			fmt.Fprintf(&b, "  %s: %d\n", st, n)
		}
	}
	b.WriteString(fmt.Sprintf("Convergence sessions (active/paused): %d\n", len(out.ConvergenceSessionsActive)))
	for _, row := range out.ConvergenceSessionsActive {
		fmt.Fprintf(&b, "  - %s :: %s [%s] %s\n", row.ID, row.Title, row.Status, row.CurrentPhase)
	}
	if out.MeasureSessionID != nil {
		b.WriteString("Measure session: " + *out.MeasureSessionID + "\n")
	}
	if out.MeasureSkipReason != emptyValue {
		b.WriteString("Measure: skipped (" + out.MeasureSkipReason + ")\n")
	} else if out.MeasureError != emptyValue {
		b.WriteString("Measure error: " + out.MeasureError + "\n")
	} else if out.MeasureCompressed != nil {
		b.WriteString("Measure: compressed JSON present (use --format json)\n")
	}
	if len(out.ObserverTips) > 0 {
		b.WriteString("\nObserver Recommendations:\n")
		for _, tip := range out.ObserverTips {
			b.WriteString(fmt.Sprintf("  * %s\n", tip))
		}
	}
	if out.SearchCompliance != nil {
		s := out.SearchCompliance.Summary
		b.WriteString(fmt.Sprintf("\nSearch Compliance (%s): %.1f%% (%d/%d zgrep, %d raw, ~%d tokens saved)\n",
			out.SearchCompliance.Window,
			s.ComplianceRatioPct,
			s.ZgrepCompliantCount,
			s.TotalSearchInvocations,
			s.RawSearchNonCompliantCount,
			s.EstimatedTokensSaved,
		))
	}
	if out.LLMSpend != nil {
		b.WriteString(formatWhatsNextLLMSpendLine(out.LLMSpend))
	}
	if len(out.StreamAdvisories) > 0 {
		b.WriteString("\nStream Advisories:\n")
		for _, adv := range out.StreamAdvisories {
			b.WriteString(fmt.Sprintf("  * [%s] (%dx) %s — %s\n", adv.PatternID, adv.Occurrences, adv.RecommendedCommand, adv.Why))
		}
	}
	if out.KernelAmbience != nil && out.KernelAmbience.StewardFocus != "" {
		b.WriteString("\nKernel steward (ambience):\n  ")
		b.WriteString(out.KernelAmbience.StewardFocus)
		b.WriteString("\n")
	}
	if out.RemedyReport != nil && out.RemedyReport.TotalApplied > 0 {
		b.WriteString("\nPrecondition & Hygiene Auto-Remedy:\n")
		for _, o := range out.RemedyReport.Outcomes {
			if o.Applied {
				b.WriteString(fmt.Sprintf("  ✓ %s: %s\n", o.Plan.Title, o.Detail))
			}
		}
	} else if len(out.RemedyRecipes) > 0 {
		b.WriteString("\nDeterministic Remedy Recipes:\n")
		for _, r := range out.RemedyRecipes {
			b.WriteString(fmt.Sprintf("  • %s\n", r))
		}
	}
	if out.FillItem != nil && out.FillItem.CommandHint != "" {
		b.WriteString("\nKernel fill (no live ATK):\n  ")
		b.WriteString(out.FillItem.Kind)
		b.WriteString(": ")
		b.WriteString(out.FillItem.Reason)
		b.WriteString("\n  ")
		b.WriteString(out.FillItem.CommandHint)
		b.WriteString("\n")
	}
	if out.GuidingStep != nil && out.GuidingStep.GuidingStep != "" {
		b.WriteString("\nGuiding step (hunger):\n  ")
		if out.GuidingStep.PolicyID != "" {
			b.WriteString(out.GuidingStep.PolicyID)
			b.WriteString(": ")
		}
		b.WriteString(out.GuidingStep.GuidingStep)
		b.WriteString("\n")
	}
	if out.Correspondence != nil {
		b.WriteString("\nCorrespondence (seat):\n")
		if out.Correspondence.SkipReason != "" {
			if out.Correspondence.SkipReason == "agent_id_required" {
				fmt.Fprintf(&b, "  skip: %s (pass --agent-id claude-code or set %s)\n", out.Correspondence.SkipReason, zqkenv.AgentID().Name())
			} else {
				fmt.Fprintf(&b, "  skip: %s\n", out.Correspondence.SkipReason)
			}
		} else {
			fmt.Fprintf(&b, "  agent_id=%s persona_id=%s hint=%s\n", out.Correspondence.AgentID, out.Correspondence.PersonaID, out.Correspondence.NextActionHint)
			fmt.Fprintf(&b, "  inbox_unacked: %d  outbox_awaiting_peer_ack: %d  registered_callbacks: %d\n", len(out.Correspondence.InboxUnacked), len(out.Correspondence.OutboxAwaitingPeerAck), len(out.Correspondence.RegisteredCallbacks))
			if out.Correspondence.ActiveAgentTask != nil {
				fmt.Fprintf(&b, "  active_agent_task: %s [%s] %s\n", out.Correspondence.ActiveAgentTask.ID, out.Correspondence.ActiveAgentTask.Status, out.Correspondence.ActiveAgentTask.Title)
			}
			for _, item := range out.Correspondence.InboxUnacked {
				fmt.Fprintf(&b, "  inbox: %s %s\n", item.EventID, item.Summary)
			}
			for _, a := range out.Correspondence.RegisteredCallbacks {
				fmt.Fprintf(&b, "  await: %s event=%s action=%s\n", a.ID, a.EventID, a.Action)
			}
		}
	}
	return b.String()
}

func compileWhatsNextDrive(out *whatsNextOut, ctx context.Context, sp workflowStorage, personaFlag string, personaIDs []string) {
	if out == nil {
		return
	}
	out.FillItem = whatsnext.CompileFillItem(out.KernelAmbience)
	planned, inProgress, exploring, validated := 0, 0, 0, 0
	if out.BacklogCountsByStatus != nil {
		planned = out.BacklogCountsByStatus["planned"]
		inProgress = out.BacklogCountsByStatus["in_progress"]
		exploring = out.BacklogCountsByStatus["exploring"]
		validated = out.BacklogCountsByStatus["validated"]
	}
	inbox, outbox := 0, 0
	if out.Correspondence != nil {
		inbox = len(out.Correspondence.InboxUnacked)
		outbox = len(out.Correspondence.OutboxAwaitingPeerAck)
	}
	planStatus := ""
	if out.PriorityPlan != nil {
		planStatus = out.PriorityPlan.Status
	}
	branchAhead := 0
	branchBehind := 0
	if out.KernelAmbience != nil {
		branchAhead = out.KernelAmbience.BranchAhead
		branchBehind = out.KernelAmbience.BranchBehind
	}
	event := interactionpolicy.ClassifyAmbience(interactionpolicy.Ambience{
		Planned:        planned,
		InProgress:     inProgress,
		Exploring:      exploring,
		Validated:      validated,
		PlanStatus:     planStatus,
		InboxUnacked:   inbox,
		OutboxAwaiting: outbox,
		BranchAhead:    branchAhead,
		BranchBehind:   branchBehind,
	})
	if event == "" {
		return
	}
	personaRef := personaFlag
	if personaRef == "" && len(personaIDs) > 0 {
		personaRef = personaIDs[0]
	}
	if personaRef == "" {
		personaRef = strings.TrimSpace(zqkenv.Persona().Get())
	}
	var persona map[string]any
	sec := pkgctx.GetSecurityContext(ctx)
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}
	if personaRef != "" && sp != nil {
		if obj, err := sp.Read(ctx, sec, personaRef); err == nil {
			persona = obj
		}
	}
	res := interactionpolicy.Evaluate(persona, event)
	if !res.Matched || res.Step == nil {
		return
	}
	policyID := res.Step.PolicyID
	hydrated := false
	// Idle catalog text must not be replaced by a GROOM-AHEAD / process-admin
	// policy body (those overlay as "column is empty").
	// Also omit nonexistent Studio policy IDs in community kernels (#1315).
	if sp != nil && policyID != "" {
		pol, err := sp.Read(ctx, sec, policyID)
		if err != nil || pol == nil {
			policyID = ""
		} else if !interactionpolicy.SkipCASOverlay(event) && interactionpolicy.OverlayFromPolicy(res.Step, pol) {
			hydrated = true
		}
	}
	drive := res.Step.GuidingStep
	hint := res.Step.CommandHint
	fill := out.FillItem
	if event == interactionpolicy.EventIdle {
		if outbox > 0 {
			drive = strings.TrimSpace(drive + " Outbox awaiting peer_ack: do not remint the same wake; keep working other kernel items.")
		}
		targetPlanID := ""
		if out.PriorityPlan != nil && out.PriorityPlan.ID != "" {
			targetPlanID = out.PriorityPlan.ID
		} else if len(out.ActivePlans) > 0 && out.ActivePlans[0].ID != "" {
			targetPlanID = out.ActivePlans[0].ID
		}

		if targetPlanID != "" && planned > 0 {
			hint = interactionpolicy.HintSwarmInit(targetPlanID)
			drive = fmt.Sprintf("Shovel-ready batch detected on %s (%d planned backlog items with resolved ambiguity). Swarm orchestration mandated over single-task claiming: hand off to deterministic swarm for concurrent TDD, race-free implementation, and canonical doc entry generation.", targetPlanID, planned)
		} else {
			hint = ""
			if fill != nil && fill.CommandHint != "" {
				hint = fill.CommandHint
				drive = strings.TrimSpace(drive + " Do this fill instead of shutdown or reminting ORCHESTRATE_PLAN: " + fill.Reason + ".")
			}
		}
	}
	if event == interactionpolicy.EventShovelReadyEmpty || event == interactionpolicy.EventStratplanAhead {
		amb := stratplanAmbientFromWhatsNext(out)
		// POL-AGENT-CAP-PRODUCT-ALIGNMENT-001: gut-check before residual fill / groom theater.
		amb.GutCheck = interactionpolicy.CompileProductDeltaGutCheck(interactionpolicy.ProductDeltaSignals{
			LeadTitleTheater: interactionpolicy.TitleLooksLikeResidualTheater(amb.LeadTitle),
		})
		drive = interactionpolicy.AppendStratplanAmbient(drive, amb)
		drive = interactionpolicy.AppendGutCheck(drive, amb.GutCheck)
		if event == interactionpolicy.EventStratplanAhead {
			hint = interactionpolicy.CompileStratplanCommandHint(amb)
		}
	}
	out.GuidingStep = &whatsNextGuidingStep{
		Event:       res.Event,
		PolicyID:    policyID,
		GuidingStep: drive,
		CommandHint: hint,
		Hydrated:    hydrated,
	}
}

func stratplanAmbientFromWhatsNext(out *whatsNextOut) interactionpolicy.StratplanAmbient {
	a := interactionpolicy.StratplanAmbient{Counts: out.BacklogCountsByStatus}
	if out.PriorityPlan != nil {
		a.LeadID = out.PriorityPlan.ID
		a.LeadTitle = out.PriorityPlan.Title
		a.LeadStatus = out.PriorityPlan.Status
	}
	if out.KernelAmbience != nil {
		a.DraftPlaneTotal = out.KernelAmbience.DraftPlaneTotal
		if al := out.KernelAmbience.StrategicAlignment; al != nil && al.Available {
			a.AlignOK = true
			a.AlignScore = al.AlignmentScore
			a.GoalGaps = al.ItemsWithoutGoals
			a.AlignMeasuredAt = al.MeasuredAt
		}
	}
	lead := ""
	if out.PriorityPlan != nil {
		lead = out.PriorityPlan.ID
	}
	refs := make([]interactionpolicy.AmbientPlanRef, 0, len(out.ActivePlans))
	for _, p := range out.ActivePlans {
		refs = append(refs, interactionpolicy.AmbientPlanRef{ID: p.ID, Status: p.Status, Shaped: p.Shaped})
	}
	a.NextPlans = interactionpolicy.RankNextPlanLabels(lead, refs)
	interactionpolicy.FinalizeAlignFreshness(&a, time.Now().UTC())
	return a
}

func buildWhatsNextCorrespondence(projectRoot, agentID, personaFlag string, personaIDs []string, activeTask map[string]any) *whatsNextCorrespondence {
	corr := &whatsNextCorrespondence{
		InboxUnacked:          []agentfeed.CorrespondenceItem{},
		OutboxAwaitingPeerAck: []agentfeed.CorrespondenceItem{},
	}
	if agentID == "" {
		corr.SkipReason = "agent_id_required"
		return corr
	}
	personaRef := personaFlag
	if personaRef == "" && len(personaIDs) > 0 {
		personaRef = personaIDs[0]
	}
	corr.AgentID = agentID
	corr.PersonaID = personaRef
	if activeTask != nil {
		id := koi.ID(activeTask)
		st := koi.Status(activeTask)
		title := koi.Title(activeTask)
		corr.ActiveAgentTask = &whatsNextActiveTask{ID: id, Status: st, Title: title}
	}
	snap, err := agentfeed.LoadCorrespondence(projectRoot, agentfeed.Seat{
		AgentID:    agentID,
		PersonaRef: personaRef,
	}, 20)
	if err != nil {
		corr.SkipReason = err.Error()
		return corr
	}
	if snap.SkipReason != "" {
		corr.SkipReason = snap.SkipReason
		return corr
	}
	corr.InboxUnacked = snap.InboxUnacked
	if corr.InboxUnacked == nil {
		corr.InboxUnacked = []agentfeed.CorrespondenceItem{}
	}
	corr.OutboxAwaitingPeerAck = snap.OutboxAwaitingPeerAck
	if corr.OutboxAwaitingPeerAck == nil {
		corr.OutboxAwaitingPeerAck = []agentfeed.CorrespondenceItem{}
	}
	corr.RegisteredCallbacks = snap.RegisteredCallbacks
	corr.NextActionHint = snap.NextActionHint
	if corr.ActiveAgentTask != nil && corr.NextActionHint == agentfeed.HintContinue {
		corr.NextActionHint = agentfeed.HintStandbyForbidden
	}
	if len(corr.InboxUnacked) > 0 {
		corr.NextActionHint = agentfeed.HintAckThenContinue
	}
	return corr
}
