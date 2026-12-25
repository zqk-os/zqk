package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	bootSchemaVersion = "zqk_agent_boot_v1"

	defaultBootPersonaRef      = "PER-COMMUNITY-TPM"
	defaultCraftsmanPersonaRef = "PER-COMMUNITY-SOFTWARE-ENGINEER"
	defaultArchitectPersonaRef = "PER-COMMUNITY-ARCHITECT"
	defaultScoutPersonaRef     = "PER-COMMUNITY-QA-ENGINEER"

	defaultFeedPendingLimit = 20
	maxFanOutBLIWorkers     = 10
)

// BootInput configures one-signal TPM boot composition.
type BootInput struct {
	TemplateID       string
	TemplateExplicit bool
	PersonaRef       string
	AgentID          string
	PlanID           string
	ProjectRoot      string
	Host             string
	Scope            agentprompt.ContextScope
	Tier             string
	Model            string
	FeedLimit        int
}

// BootOpenBLI summarizes an open backlog item under the active priority plan.
type BootOpenBLI struct {
	ID          string `json:"id" yaml:"id"`
	Title       string `json:"title" yaml:"title"`
	Status      string `json:"status" yaml:"status"`
	Priority    string `json:"priority,omitempty" yaml:"priority,omitempty"`
	ModelTier   string `json:"model_tier,omitempty" yaml:"model_tier,omitempty"`
	Complexity  string `json:"complexity,omitempty" yaml:"complexity,omitempty"`
	PersonaRef  string `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// BootFeedSummary captures pending inbox/outbox correspondence for a seat.
type BootFeedSummary struct {
	AgentID              string `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	PersonaID            string `json:"persona_id,omitempty" yaml:"persona_id,omitempty"`
	InboxUnackedCount    int    `json:"inbox_unacked_count" yaml:"inbox_unacked_count"`
	OutboxAwaitingCount  int    `json:"outbox_awaiting_peer_ack_count" yaml:"outbox_awaiting_peer_ack_count"`
	NextActionHint       string `json:"next_action_hint,omitempty" yaml:"next_action_hint,omitempty"`
	SkipReason           string `json:"skip_reason,omitempty" yaml:"skip_reason,omitempty"`
	InboxUnacked         any    `json:"inbox_unacked,omitempty" yaml:"inbox_unacked,omitempty"`
	OutboxAwaitingPeerAk any    `json:"outbox_awaiting_peer_ack,omitempty" yaml:"outbox_awaiting_peer_ack,omitempty"`
}

// BootLiveState captures live whats-next + open BLIs + feed pending state.
type BootLiveState struct {
	ActivePlan                *whatsnext.WhatsNextPriorityPlan  `json:"active_plan,omitempty" yaml:"active_plan,omitempty"`
	ActivePlans               []whatsnext.WhatsNextPriorityPlan `json:"active_plans,omitempty" yaml:"active_plans,omitempty"`
	RunwayDepth               int                               `json:"runway_depth" yaml:"runway_depth"`
	BacklogCountsByStatus     map[string]int                    `json:"backlog_counts_by_status" yaml:"backlog_counts_by_status"`
	OpenBLIs                  []BootOpenBLI                     `json:"open_blis" yaml:"open_blis"`
	AgentInstruction          string                            `json:"agent_instruction,omitempty" yaml:"agent_instruction,omitempty"`
	PackagingCue              string                            `json:"packaging_cue,omitempty" yaml:"packaging_cue,omitempty"`
	StrategicReplenishmentCue string                            `json:"strategic_replenishment_cue,omitempty" yaml:"strategic_replenishment_cue,omitempty"`
	FeedPending               BootFeedSummary                   `json:"feed_pending" yaml:"feed_pending"`
}

// ModelTierRoute maps a routing tier to its resolved host model and role scope.
type ModelTierRoute struct {
	Tier             string `json:"tier" yaml:"tier"`
	RecommendedModel string `json:"recommended_model" yaml:"recommended_model"`
	RoleScope        string `json:"role_scope" yaml:"role_scope"`
}

// FanOutWorkerSpec describes one subagent dispatch entry in the fan-out manifest.
type FanOutWorkerSpec struct {
	BLIID             string `json:"bli_id,omitempty" yaml:"bli_id,omitempty"`
	Title             string `json:"title" yaml:"title"`
	Role              string `json:"role" yaml:"role"`
	PersonaRef        string `json:"persona_ref" yaml:"persona_ref"`
	PromptTemplateRef string `json:"prompt_template_ref" yaml:"prompt_template_ref"`
	ModelTier         string `json:"model_tier" yaml:"model_tier"`
	RecommendedModel  string `json:"recommended_model" yaml:"recommended_model"`
	PrepareContextCmd string `json:"prepare_context_cmd" yaml:"prepare_context_cmd"`
	PreSubagentHook   string `json:"pre_subagent_hook" yaml:"pre_subagent_hook"`
}

// SubagentFanOutManifest is the structured dispatch contract for worker subagents.
type SubagentFanOutManifest struct {
	WorkerPromptTemplateID  string                    `json:"worker_prompt_template_id" yaml:"worker_prompt_template_id"`
	WorkerPromptSource      string                    `json:"worker_prompt_source" yaml:"worker_prompt_source"`
	PreSubagentHookRequired bool                      `json:"pre_subagent_hook_required" yaml:"pre_subagent_hook_required"`
	PreSubagentHookCommand  string                    `json:"pre_subagent_hook_command" yaml:"pre_subagent_hook_command"`
	BypassProhibited        bool                      `json:"bypass_prohibited" yaml:"bypass_prohibited"`
	ModelRoutingPolicy      map[string]ModelTierRoute `json:"model_routing_policy" yaml:"model_routing_policy"`
	Workers                 []FanOutWorkerSpec        `json:"workers" yaml:"workers"`
}

// BootOutput is the complete one-signal TPM boot response.
type BootOutput struct {
	Schema           string                               `json:"schema" yaml:"schema"`
	PromptTemplate   agentprompt.PromptTemplateResolution `json:"prompt_template" yaml:"prompt_template"`
	PersonaRef       string                               `json:"persona_ref" yaml:"persona_ref"`
	Host             string                               `json:"host" yaml:"host"`
	Scope            string                               `json:"scope" yaml:"scope"`
	ContextHash      string                               `json:"context_hash" yaml:"context_hash"`
	RecommendedTier  string                               `json:"recommended_tier" yaml:"recommended_tier"`
	RecommendedModel string                               `json:"recommended_model" yaml:"recommended_model"`
	RoutingSource    string                               `json:"routing_source" yaml:"routing_source"`
	LiveState        BootLiveState                        `json:"live_state" yaml:"live_state"`
	FanOutManifest   SubagentFanOutManifest               `json:"fan_out_manifest" yaml:"fan_out_manifest"`
	Warnings         []string                             `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	BootPrompt       string                               `json:"boot_prompt" yaml:"boot_prompt"`
	SeatedRoot       string                               `json:"seated_root,omitempty" yaml:"seated_root,omitempty"`
	RootID           string                               `json:"root_id,omitempty" yaml:"root_id,omitempty"`
	NodeSovereignty  nodesovereignty.Report               `json:"node_sovereignty" yaml:"node_sovereignty"`
}

// ToOutputMap converts BootOutput to a flat map compatible with cli.FormatOutput (json/yaml/table).
func (b *BootOutput) ToOutputMap() map[string]any {
	activePlanID := ""
	if b.LiveState.ActivePlan != nil {
		activePlanID = b.LiveState.ActivePlan.ID
	}
	out := map[string]any{
		"schema":            b.Schema,
		"template_id":       b.PromptTemplate.TemplateID,
		"template_source":   b.PromptTemplate.Source,
		"persona_ref":       b.PersonaRef,
		"host":              b.Host,
		"scope":             b.Scope,
		"context_hash":      b.ContextHash,
		"recommended_tier":  b.RecommendedTier,
		"recommended_model": b.RecommendedModel,
		"routing_source":    b.RoutingSource,
		"active_plan_id":    activePlanID,
		"runway_depth":      b.LiveState.RunwayDepth,
		"open_bli_count":    len(b.LiveState.OpenBLIs),
		"fan_out_workers":   len(b.FanOutManifest.Workers),
		"pre_subagent_hook": b.FanOutManifest.PreSubagentHookCommand,
		"prompt_template":   b.PromptTemplate,
		"live_state":        b.LiveState,
		"fan_out_manifest":  b.FanOutManifest,
		"boot_prompt":       b.BootPrompt,
		"seated_root":       b.SeatedRoot,
		"root_id":           b.RootID,
		"node_sovereignty":  b.NodeSovereignty,
	}
	if len(b.Warnings) > 0 {
		out["warnings"] = b.Warnings
	}
	return out
}

// NewBootCmd creates the `zqk agent boot` command (also aliased top-level as `zqk go`).
func NewBootCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentBootCommandBuilder()
	cmd.RunE = cli.WithProcessor(runBoot)
	return cmd
}

// NewGoCmd creates the top-level `zqk go` alias for `zqk agent boot`.
func NewGoCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGoCommandBuilder()
	cmd.RunE = cli.WithProcessor(runBoot)
	return cmd
}

func runBoot(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	return withProcStorage(proc, func(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) error {

		var flags clipkg.FlagBag
		templateFlag := flags.String(cmd, "template")
		personaRef := flags.String(cmd, "persona-ref")
		agentID := flags.String(cmd, "agent-id")
		planID := flags.String(cmd, "plan-id")
		hostFlag := flags.String(cmd, "host")
		scopeFlag := flags.String(cmd, "scope")
		tierFlag := flags.String(cmd, "tier")
		modelFlag := flags.String(cmd, "model")
		limit := flags.Int(cmd, "limit")
		if err := flags.Err(); err != nil {
			return err
		}

		if err := agentprompt.ValidatePromptHost(hostFlag); err != nil {
			return err
		}
		if err := agentprompt.ValidateContextScope(scopeFlag); err != nil {
			return err
		}
		if trimmedTier := strings.TrimSpace(tierFlag); trimmedTier != "" {
			if _, ok := router.ParseModelTier(trimmedTier); !ok {
				return errfmt.Errorf("unsupported --tier %q: expected one of fast, standard, heavy, local, inherit", tierFlag)
			}
		}

		resolvedAgentID := strings.TrimSpace(agentID)
		if resolvedAgentID == "" {
			resolvedAgentID = strings.TrimSpace(zqkenv.AgentID().Get())
		}

		templateExplicit := cmd.Flags().Changed("template") || strings.TrimSpace(templateFlag) != ""
		out, err := AssembleBootDirective(ctx, sec, sp, BootInput{
			TemplateID:       strings.TrimSpace(templateFlag),
			TemplateExplicit: templateExplicit,
			PersonaRef:       strings.TrimSpace(personaRef),
			AgentID:          resolvedAgentID,
			PlanID:           strings.TrimSpace(planID),
			ProjectRoot:      proc.ProjectRoot(),
			Host:             strings.TrimSpace(hostFlag),
			Scope:            agentprompt.NormalizeContextScope(scopeFlag),
			Tier:             strings.TrimSpace(tierFlag),
			Model:            strings.TrimSpace(modelFlag),
			FeedLimit:        limit,
		})
		if err != nil {
			return err
		}

		if cli.GetFormat(cmd) == cli.FormatAgentPrompt {
			return cli.WriteOutput(cmd, []byte(out.BootPrompt+"\n"))
		}
		return cli.FormatOutput(cmd, out.ToOutputMap())
	})
}

// AssembleBootDirective composes prompt_template + whats-next + feed pending + prepare-context + fan-out manifest.
func AssembleBootDirective(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in BootInput,
) (*BootOutput, error) {
	if sp == nil || sec == nil {
		return nil, errPreparedContextStorage
	}

	personaRef := strings.TrimSpace(in.PersonaRef)
	if personaRef == "" {
		personaRef = defaultBootPersonaRef
	}

	// 1. Resolve TPM boot and worker fan-out prompt_templates.
	bootTmpl, fanoutTmpl, warnings, err := resolveBootTemplates(ctx, sec, sp, in)
	if err != nil {
		return nil, err
	}

	// 2. Resolve live kernel state: whats-next + open BLIs + feed pending.
	liveState, activePlanLabel := loadBootLiveState(ctx, sec, sp, in, personaRef, &warnings)

	// 3. Compose prepare-context with persona, skills, active policies, and model routing.
	prepared, err := assembleBootPreparedContext(ctx, sec, sp, in, personaRef, activePlanLabel, liveState)
	if err != nil {
		return nil, err
	}

	resolvedHost := prepared.Host
	recommendedTier := prepared.RecommendedTier
	recommendedModel := prepared.RecommendedModel
	if recommendedTier == "" || recommendedTier == router.TierInherit {
		recommendedTier = router.TierHeavy
		recommendedModel = agentdelivery.ResolveHostModelAlias(resolvedHost, recommendedTier)
	}

	// 4. Build model routing policy and structured subagent fan-out manifest.
	routingPolicy := buildBootModelRoutingPolicy(resolvedHost)
	fanOutManifest := buildSubagentFanOutManifest(resolvedHost, fanoutTmpl, liveState.OpenBLIs, routingPolicy)

	// 5. Render composite agent-prompt directive.
	bootPrompt := renderBootPrompt(bootTmpl, personaRef, resolvedHost, recommendedTier, recommendedModel, liveState, fanOutManifest, warnings, prepared.Prompt)

	return &BootOutput{
		Schema:           bootSchemaVersion,
		PromptTemplate:   bootTmpl,
		PersonaRef:       prepared.Persona,
		Host:             resolvedHost,
		Scope:            string(prepared.Scope),
		ContextHash:      prepared.ContextHash,
		RecommendedTier:  string(recommendedTier),
		RecommendedModel: recommendedModel,
		RoutingSource:    string(prepared.RoutingSource),
		LiveState:        liveState,
		FanOutManifest:   fanOutManifest,
		Warnings:         warnings,
		BootPrompt:       bootPrompt,
		SeatedRoot:       in.ProjectRoot,
		RootID:           hostservice.RootID(in.ProjectRoot),
		NodeSovereignty:  nodesovereignty.Assess(in.ProjectRoot),
	}, nil
}

func resolveBootTemplates(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in BootInput,
) (bootTmpl, fanoutTmpl agentprompt.PromptTemplateResolution, warnings []string, err error) {
	// Resolve TPM boot prompt_template (fail-closed if explicit & missing; graceful fallback if default & unseeded).
	bootTmpl, err = agentprompt.ResolvePromptTemplate(ctx, sp, sec, in.TemplateID, in.TemplateExplicit)
	if err != nil {
		return agentprompt.PromptTemplateResolution{}, agentprompt.PromptTemplateResolution{}, nil, err
	}
	if bootTmpl.Warning != "" {
		warnings = append(warnings, bootTmpl.Warning)
	}

	// Resolve worker fan-out prompt_template (graceful fallback with warning if unseeded).
	fanoutTmpl, err = agentprompt.ResolvePromptTemplate(ctx, sp, sec, agentprompt.FanoutSubagentWorkerTemplateID, false)
	if err != nil {
		return agentprompt.PromptTemplateResolution{}, agentprompt.PromptTemplateResolution{}, nil, err
	}
	if fanoutTmpl.Warning != "" {
		warnings = append(warnings, fanoutTmpl.Warning)
	}
	return bootTmpl, fanoutTmpl, warnings, nil
}

func loadBootLiveState(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in BootInput,
	personaRef string,
	warnings *[]string,
) (BootLiveState, string) {
	wnOut, wnErr := whatsnext.Execute(ctx, sp, in.ProjectRoot, &whatsnext.QueryRequest{
		PriorityPlanID:    strings.TrimSpace(in.PlanID),
		SkipMeasure:       true,
		AgentID:           strings.TrimSpace(in.AgentID),
		SkipPersonaFilter: true,
	})
	if wnErr != nil {
		*warnings = append(*warnings, fmt.Sprintf("whats-next degraded: %v", wnErr))
		wnOut = &whatsnext.WhatsNextOut{BacklogCountsByStatus: map[string]int{}}
	}

	activePlanID := ""
	activePlanLabel := "no active priority plan"
	if wnOut.PriorityPlan != nil && wnOut.PriorityPlan.ID != "" {
		activePlanID = wnOut.PriorityPlan.ID
		activePlanLabel = fmt.Sprintf("%s (%s, status=%s)", wnOut.PriorityPlan.ID, wnOut.PriorityPlan.Title, wnOut.PriorityPlan.Status)
	}

	openBLIs := listOpenPlanBLIs(ctx, sec, sp, activePlanID)

	feedLimit := in.FeedLimit
	if feedLimit <= 0 {
		feedLimit = defaultFeedPendingLimit
	}
	feedSummary := loadBootFeedSummary(in.ProjectRoot, in.AgentID, personaRef, feedLimit, warnings)

	return BootLiveState{
		ActivePlan:                wnOut.PriorityPlan,
		ActivePlans:               wnOut.ActivePlans,
		RunwayDepth:               wnOut.RunwayDepth,
		BacklogCountsByStatus:     wnOut.BacklogCountsByStatus,
		OpenBLIs:                  openBLIs,
		AgentInstruction:          wnOut.AgentInstruction,
		PackagingCue:              wnOut.PackagingCue,
		StrategicReplenishmentCue: wnOut.StrategicReplenishmentCue,
		FeedPending:               feedSummary,
	}, activePlanLabel
}

func assembleBootPreparedContext(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	in BootInput,
	personaRef string,
	activePlanLabel string,
	liveState BootLiveState,
) (PreparedContext, error) {
	bootDesc := fmt.Sprintf(
		"One-signal TPM boot directive for %s (runway_depth=%d, open_blis=%d, pending_inbox=%d). Coordinate atomic subagent fan-out via %s while honoring %s.",
		activePlanLabel,
		liveState.RunwayDepth,
		len(liveState.OpenBLIs),
		liveState.FeedPending.InboxUnackedCount,
		agentprompt.FanoutSubagentWorkerTemplateID,
		paths.CLIInvocation(agentprompt.PreSubagentHookSubcommand),
	)

	return AssemblePreparedContext(ctx, sec, sp, PreparedContextInput{
		Persona:          personaRef,
		Description:      bootDesc,
		ProjectRoot:      in.ProjectRoot,
		Depth:            1,
		IncludeTDD:       true,
		Host:             strings.TrimSpace(in.Host),
		Tier:             strings.TrimSpace(in.Tier),
		Model:            strings.TrimSpace(in.Model),
		Scope:            agentprompt.NormalizeContextScope(string(in.Scope)),
		SkipAuditPersist: true,
	})
}

func loadBootFeedSummary(projectRoot, agentID, personaRef string, limit int, warnings *[]string) BootFeedSummary {
	snap, err := agentfeed.LoadCorrespondence(projectRoot, agentfeed.Seat{
		AgentID:    strings.TrimSpace(agentID),
		PersonaRef: strings.TrimSpace(personaRef),
	}, limit)
	if err != nil {
		*warnings = append(*warnings, fmt.Sprintf("feed pending unavailable: %v", err))
		return BootFeedSummary{
			AgentID:    strings.TrimSpace(agentID),
			PersonaID:  strings.TrimSpace(personaRef),
			SkipReason: "feed_load_error",
		}
	}
	return BootFeedSummary{
		AgentID:              snap.AgentID,
		PersonaID:            snap.PersonaID,
		InboxUnackedCount:    len(snap.InboxUnacked),
		OutboxAwaitingCount:  len(snap.OutboxAwaitingPeerAck),
		NextActionHint:       snap.NextActionHint,
		SkipReason:           snap.SkipReason,
		InboxUnacked:         snap.InboxUnacked,
		OutboxAwaitingPeerAk: snap.OutboxAwaitingPeerAck,
	}
}

func listOpenPlanBLIs(ctx context.Context, _ *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, planID string) []BootOpenBLI {
	if sp == nil || strings.TrimSpace(planID) == "" {
		return []BootOpenBLI{}
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := &pkgctx.StorageContext{}
	qb := storage.DefaultQueryFactory.
		NotArchived(objects.KindBacklogItem).
		AndFilter(objects.FieldKeyPriorityPlanRef, planID)
	res, err := sp.List(ctx, secCtx, storageCtx, qb.Build())
	if err != nil || res == nil {
		return []BootOpenBLI{}
	}

	open := make([]BootOpenBLI, 0, len(res.Objects))
	for _, obj := range res.Objects {
		if koi.GetString(obj, objects.FieldKeyPriorityPlanRef) != planID {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(koi.Status(obj)))
		if isTerminalBLIStatus(st) {
			continue
		}
		persona := firstStringRef(obj[objects.FieldKeyPersonaRefs])
		open = append(open, BootOpenBLI{
			ID:          koi.ID(obj),
			Title:       strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)),
			Status:      st,
			Priority:    strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPriority)),
			ModelTier:   strings.TrimSpace(objects.GetString(obj, objects.FieldKeyModelTier)),
			Complexity:  strings.TrimSpace(objects.GetString(obj, "complexity")),
			PersonaRef:  persona,
			Description: strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription)),
		})
	}

	sort.Slice(open, func(i, j int) bool {
		ri, rj := bliStatusRank(open[i].Status), bliStatusRank(open[j].Status)
		if ri != rj {
			return ri < rj
		}
		return open[i].ID < open[j].ID
	})
	return open
}

func isTerminalBLIStatus(status string) bool {
	switch status {
	case "complete", "completed", "done", "closed", "cancelled", "canceled", "archived", "superseded", "rejected":
		return true
	default:
		return false
	}
}

func bliStatusRank(status string) int {
	switch status {
	case "in_progress":
		return 0
	case "planned":
		return 1
	case "validated":
		return 2
	case "originated":
		return 3
	case "blocked":
		return 4
	default:
		return 5
	}
}

func firstStringRef(raw any) string {
	switch v := raw.(type) {
	case []string:
		if len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	case string:
		return strings.TrimSpace(v)
	}
	return ""
}

func buildBootModelRoutingPolicy(host string) map[string]ModelTierRoute {
	return map[string]ModelTierRoute{
		"tpm_arch": {
			Tier:             string(router.TierHeavy),
			RecommendedModel: agentdelivery.ResolveHostModelAlias(host, router.TierHeavy),
			RoleScope:        "TPM orchestration, architecture, security, and cross-cutting design",
		},
		"implementation": {
			Tier:             string(router.TierStandard),
			RecommendedModel: agentdelivery.ResolveHostModelAlias(host, router.TierStandard),
			RoleScope:        "Implementation craftsmen, TDD coding, and CLI/package feature delivery",
		},
		"search_triage": {
			Tier:             string(router.TierFast),
			RecommendedModel: agentdelivery.ResolveHostModelAlias(host, router.TierFast),
			RoleScope:        "Codebase search, read-only scouts, QA verification, and issue triage",
		},
	}
}

func buildSubagentFanOutManifest(
	host string,
	fanoutTmpl agentprompt.PromptTemplateResolution,
	openBLIs []BootOpenBLI,
	routingPolicy map[string]ModelTierRoute,
) SubagentFanOutManifest {
	hookCmd := paths.CLIInvocation(agentprompt.PreSubagentHookSubcommand)
	workers := make([]FanOutWorkerSpec, 0)

	if len(openBLIs) > 0 {
		limit := len(openBLIs)
		if limit > maxFanOutBLIWorkers {
			limit = maxFanOutBLIWorkers
		}
		for _, bli := range openBLIs[:limit] {
			role, persona, tier := classifyWorkerForBLI(bli)
			workers = append(workers, FanOutWorkerSpec{
				BLIID:             bli.ID,
				Title:             bli.Title,
				Role:              role,
				PersonaRef:        persona,
				PromptTemplateRef: agentprompt.FanoutSubagentWorkerTemplateID,
				ModelTier:         string(tier),
				RecommendedModel:  agentdelivery.ResolveHostModelAlias(host, tier),
				PrepareContextCmd: paths.CLIInvocation(fmt.Sprintf("agent prepare-context %s --persona-ref %s --tier %s", bli.ID, persona, tier)),
				PreSubagentHook:   hookCmd,
			})
		}
	} else {
		workers = []FanOutWorkerSpec{
			{
				Title:             "Architecture & Design Review Lane",
				Role:              "architect",
				PersonaRef:        defaultArchitectPersonaRef,
				PromptTemplateRef: agentprompt.FanoutSubagentWorkerTemplateID,
				ModelTier:         string(router.TierHeavy),
				RecommendedModel:  agentdelivery.ResolveHostModelAlias(host, router.TierHeavy),
				PrepareContextCmd: paths.CLIInvocation(fmt.Sprintf("agent prepare-context --persona-ref %s --tier %s --description \"<scope>\"", defaultArchitectPersonaRef, router.TierHeavy)),
				PreSubagentHook:   hookCmd,
			},
			{
				Title:             "Implementation Craftsman Lane",
				Role:              "craftsman",
				PersonaRef:        defaultCraftsmanPersonaRef,
				PromptTemplateRef: agentprompt.FanoutSubagentWorkerTemplateID,
				ModelTier:         string(router.TierStandard),
				RecommendedModel:  agentdelivery.ResolveHostModelAlias(host, router.TierStandard),
				PrepareContextCmd: paths.CLIInvocation(fmt.Sprintf("agent prepare-context --persona-ref %s --tier %s --description \"<scope>\"", defaultCraftsmanPersonaRef, router.TierStandard)),
				PreSubagentHook:   hookCmd,
			},
			{
				Title:             "Search & Triage Scout Lane",
				Role:              "scout",
				PersonaRef:        defaultScoutPersonaRef,
				PromptTemplateRef: agentprompt.FanoutSubagentWorkerTemplateID,
				ModelTier:         string(router.TierFast),
				RecommendedModel:  agentdelivery.ResolveHostModelAlias(host, router.TierFast),
				PrepareContextCmd: paths.CLIInvocation(fmt.Sprintf("agent prepare-context --persona-ref %s --tier %s --description \"<scope>\"", defaultScoutPersonaRef, router.TierFast)),
				PreSubagentHook:   hookCmd,
			},
		}
	}

	return SubagentFanOutManifest{
		WorkerPromptTemplateID:  agentprompt.FanoutSubagentWorkerTemplateID,
		WorkerPromptSource:      fanoutTmpl.Source,
		PreSubagentHookRequired: true,
		PreSubagentHookCommand:  hookCmd,
		BypassProhibited:        true,
		ModelRoutingPolicy:      routingPolicy,
		Workers:                 workers,
	}
}

func classifyWorkerForBLI(bli BootOpenBLI) (role string, personaRef string, tier router.ModelTier) {
	personaRef = strings.TrimSpace(bli.PersonaRef)
	lowerText := strings.ToLower(bli.Title + " " + bli.Description)

	if personaRef == "" {
		switch {
		case strings.Contains(lowerText, "architect") || strings.Contains(lowerText, "security") || strings.Contains(lowerText, "adr") || strings.Contains(lowerText, "redesign"):
			personaRef = defaultArchitectPersonaRef
		case strings.Contains(lowerText, "triage") || strings.Contains(lowerText, "scout") || strings.Contains(lowerText, "search") || strings.Contains(lowerText, "audit"):
			personaRef = defaultScoutPersonaRef
		default:
			personaRef = defaultCraftsmanPersonaRef
		}
	}

	// Determine tier: explicit BLI model_tier > explicit complexity > persona/text heuristic.
	if bli.ModelTier != "" {
		if parsed, ok := router.ParseModelTierCompat(bli.ModelTier); ok {
			tier = parsed
		}
	}
	if tier == "" && bli.Complexity != "" {
		if parsed, ok := router.ResolveComplexityTier(bli.Complexity); ok {
			tier = parsed
		}
	}
	if tier == "" {
		tier = router.ResolveTier(personaRef, router.ClassifyTaskComplexity(bli.Title, bli.Description))
	}
	if tier == "" || tier == router.TierInherit {
		tier = router.TierStandard
	}

	switch tier {
	case router.TierHeavy:
		role = "architect"
	case router.TierFast:
		role = "scout"
	default:
		role = "craftsman"
	}
	return role, personaRef, tier
}

func renderBootPrompt(
	bootTmpl agentprompt.PromptTemplateResolution,
	personaRef string,
	host string,
	tier router.ModelTier,
	model string,
	live BootLiveState,
	manifest SubagentFanOutManifest,
	warnings []string,
	preparedPrompt string,
) string {
	var sb strings.Builder
	sb.WriteString("# One-Signal TPM Boot Directive\n")
	fmt.Fprintf(&sb, "template_id: %s (source: %s)\n", bootTmpl.TemplateID, bootTmpl.Source)
	fmt.Fprintf(&sb, "persona_ref: %s | host: %s | model_tier: %s | recommended_model: %s\n\n", personaRef, host, tier, model)

	if len(warnings) > 0 {
		sb.WriteString("## Boot Warnings\n")
		for _, w := range warnings {
			sb.WriteString("- " + w + "\n")
		}
		sb.WriteString("\n")
	}

	sb.WriteString("## Prompt Template Contract\n")
	sb.WriteString(bootTmpl.Body)
	sb.WriteString("\n\n")

	sb.WriteString("## Live Kernel State (whats-next + feed pending)\n")
	if live.ActivePlan != nil {
		fmt.Fprintf(&sb, "- active_plan: %s (%s) [%s]\n", live.ActivePlan.ID, live.ActivePlan.Title, live.ActivePlan.Status)
	} else {
		sb.WriteString("- active_plan: none\n")
	}
	fmt.Fprintf(&sb, "- runway_depth: %d\n", live.RunwayDepth)
	if live.AgentInstruction != "" {
		fmt.Fprintf(&sb, "- agent_instruction: %s\n", live.AgentInstruction)
	}
	if live.StrategicReplenishmentCue != "" {
		fmt.Fprintf(&sb, "- strategic_replenishment_cue: %s\n", live.StrategicReplenishmentCue)
	}
	fmt.Fprintf(&sb, "- open_blis: %d\n", len(live.OpenBLIs))
	for _, bli := range live.OpenBLIs {
		fmt.Fprintf(&sb, "  - %s [%s]: %s\n", bli.ID, bli.Status, bli.Title)
	}
	fmt.Fprintf(&sb, "- feed_pending: inbox_unacked=%d, outbox_awaiting_peer_ack=%d", live.FeedPending.InboxUnackedCount, live.FeedPending.OutboxAwaitingCount)
	if live.FeedPending.SkipReason != "" {
		fmt.Fprintf(&sb, " (skip_reason=%s)", live.FeedPending.SkipReason)
	}
	sb.WriteString("\n\n")

	sb.WriteString("## Model Routing Policy\n")
	for _, key := range []string{"tpm_arch", "implementation", "search_triage"} {
		if route, ok := manifest.ModelRoutingPolicy[key]; ok {
			fmt.Fprintf(&sb, "- %s: tier=%s, model=%s — %s\n", key, route.Tier, route.RecommendedModel, route.RoleScope)
		}
	}
	sb.WriteString("\n")

	sb.WriteString("## Subagent Fan-Out Manifest\n")
	fmt.Fprintf(&sb, "- worker_prompt_template_id: %s (source: %s)\n", manifest.WorkerPromptTemplateID, manifest.WorkerPromptSource)
	fmt.Fprintf(&sb, "- pre_subagent_hook: REQUIRED (`PreToolUse` `%s`; bypass prohibited)\n", manifest.PreSubagentHookCommand)
	for _, w := range manifest.Workers {
		if w.BLIID != "" {
			fmt.Fprintf(&sb, "- [%s] %s (%s, tier=%s, model=%s) -> `%s`\n", w.BLIID, w.Title, w.PersonaRef, w.ModelTier, w.RecommendedModel, w.PrepareContextCmd)
		} else {
			fmt.Fprintf(&sb, "- [%s] %s (%s, tier=%s, model=%s) -> `%s`\n", w.Role, w.Title, w.PersonaRef, w.ModelTier, w.RecommendedModel, w.PrepareContextCmd)
		}
	}
	sb.WriteString("\n")

	if strings.TrimSpace(preparedPrompt) != "" {
		sb.WriteString("## Prepared Context (prepare-context)\n")
		sb.WriteString(preparedPrompt)
		sb.WriteString("\n")
	}

	return strings.TrimSpace(sb.String())
}
