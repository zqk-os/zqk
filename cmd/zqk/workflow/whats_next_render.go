package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/tpm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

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

func applyOffMainEvidenceAdvisories(ctx context.Context, sp storage.ObjectStorageProvider, out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	if advisories := whatsnext.EvaluateOffMainEvidenceAdvisories(ctx, sp, projectRoot); len(advisories) > 0 {
		out.OffMainEvidenceAdvisories = advisories
	}
}

func applyWhatsNextStandingDecisions(ctx context.Context, sp storage.ObjectStorageProvider, out *whatsNextOut, projectRoot, agentID string, personaIDs []string) {
	if out == nil {
		return
	}
	out.StandingDecisions, out.Delegations = whatsnext.LoadStandingDecisions(ctx, sp, projectRoot, agentID, personaIDs)
	out.OpenQuestionsCount = whatsnext.CountOpenQuestions(ctx, sp)
}

func applyLLMSpendSummary(out *whatsNextOut, projectRoot string) {
	if out == nil {
		return
	}
	if spend := whatsnext.EvaluateLLMSpend(projectRoot); spend != nil {
		out.LLMSpend = spend
	}
}

func enrichWhatsNextRemedies(cmd *cobra.Command, projectRoot string, out *whatsNextOut) {
	if projectRoot == emptyValue || out == nil {
		return
	}
	autoRemedy, flagErr := cmd.Flags().GetBool("auto-remedy")
	if flagErr != nil {
		autoRemedy = false
	}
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
	errPart := ""
	if s.ErrorRuns > 0 {
		errPart = fmt.Sprintf(" (%d %s)", s.ErrorRuns, strutil.Pluralize("error", s.ErrorRuns))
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
		strutil.Pluralize("run", s.Runs),
		errPart,
		s.TotalTokens,
		modelPart,
		usageHint,
	)
}

func formatWhatsNextTable(out whatsNextOut) string {
	var b strings.Builder
	writeWhatsNextTableSummary(&b, out)
	writeWhatsNextTableSignals(&b, out)
	writeWhatsNextTableGuidance(&b, out)
	writeWhatsNextTableCorrespondence(&b, out)
	writeWhatsNextTableDelegations(&b, out)
	return b.String()
}

func writeWhatsNextTableSummary(b *strings.Builder, out whatsNextOut) {
	b.WriteString("Workflow whats-next (composite)\n")
	b.WriteString("=================================\n")
	b.WriteString("Schema: " + out.Schema + "\n")
	if out.PriorityPlan != nil {
		fmt.Fprintf(b, "Priority plan: %s (%s) [%s]\n", out.PriorityPlan.Title, out.PriorityPlan.ID, out.PriorityPlan.Status)
	} else {
		b.WriteString("Priority plan: (none resolved)\n")
	}
	if out.PackagingCue != emptyValue {
		fmt.Fprintf(b, "Packaging cue: %s\n", out.PackagingCue)
	}
	if out.StrategicReplenishmentCue != emptyValue {
		fmt.Fprintf(b, "Strategic replenishment (anticipatory runway <= 1):\n  %s\n", out.StrategicReplenishmentCue)
	}
	if out.MaterializedViewRecovering || out.MaterializedViewStale {
		fmt.Fprintf(b, "Materialized view: recovering (%s)\n", out.MaterializedViewDegradedReason)
	}
	if len(out.BacklogCountsByStatus) > 0 {
		b.WriteString("Backlog counts by status:\n")
		for st, n := range out.BacklogCountsByStatus {
			fmt.Fprintf(b, "  %s: %d\n", st, n)
		}
	}
	fmt.Fprintf(b, "Convergence sessions (active/paused): %d\n", len(out.ConvergenceSessionsActive))
	for _, row := range out.ConvergenceSessionsActive {
		fmt.Fprintf(b, "  - %s :: %s [%s] %s\n", row.ID, row.Title, row.Status, row.CurrentPhase)
	}
	if out.MeasureSessionID != nil {
		b.WriteString("Measure session: " + *out.MeasureSessionID + "\n")
	}
	switch {
	case out.MeasureSkipReason != emptyValue:
		b.WriteString("Measure: skipped (" + out.MeasureSkipReason + ")\n")
	case out.MeasureError != emptyValue:
		b.WriteString("Measure error: " + out.MeasureError + "\n")
	case out.MeasureCompressed != nil:
		b.WriteString("Measure: compressed JSON present (use --format json)\n")
	}
}

func writeWhatsNextTableSignals(b *strings.Builder, out whatsNextOut) {
	if len(out.ObserverTips) > 0 {
		b.WriteString("\nObserver Recommendations:\n")
		for _, tip := range out.ObserverTips {
			fmt.Fprintf(b, "  * %s\n", tip)
		}
	}
	if out.SearchCompliance != nil {
		s := out.SearchCompliance.Summary
		fmt.Fprintf(b, "\nSearch Compliance (%s): %.1f%% (%d/%d zgrep, %d raw, ~%d tokens saved)\n",
			out.SearchCompliance.Window,
			s.ComplianceRatioPct,
			s.ZgrepCompliantCount,
			s.TotalSearchInvocations,
			s.RawSearchNonCompliantCount,
			s.EstimatedTokensSaved)
	}
	if out.LLMSpend != nil {
		b.WriteString(formatWhatsNextLLMSpendLine(out.LLMSpend))
	}
	if len(out.StreamAdvisories) > 0 {
		b.WriteString("\nStream Advisories:\n")
		for _, adv := range out.StreamAdvisories {
			fmt.Fprintf(b, "  * [%s] (%dx) %s — %s\n", adv.PatternID, adv.Occurrences, adv.RecommendedCommand, adv.Why)
		}
	}
	if len(out.OffMainEvidenceAdvisories) > 0 {
		b.WriteString("\nOff-Main Completion Evidence Advisories (non-blocking):\n")
		for _, adv := range out.OffMainEvidenceAdvisories {
			planLabel := adv.PlanID
			if planLabel == "" {
				planLabel = "standalone"
			}
			fmt.Fprintf(b, "  * %s (plan %s): commits [%s] not on %s — %s\n",
				adv.BLIID, planLabel, strings.Join(adv.OffMainSHAs, ", "), adv.DefaultBranch, adv.RecoveryHint)
		}
	}
	if len(out.SampleReachability) > 0 {
		b.WriteString("\nSample Target Reachability:\n")
		for _, sr := range out.SampleReachability {
			fmt.Fprintf(b, "  * [%s] (%s) %d/%d samples (%.2f/day, deadline %s) — %s\n",
				sr.ObjectID, sr.Kind, sr.ObservedSamples, sr.SampleTarget, sr.ObservedRatePerDay, sr.Deadline, sr.Signal)
		}
	}
	if out.KernelAmbience != nil && out.KernelAmbience.StewardFocus != "" {
		b.WriteString("\nKernel steward (ambience):\n  ")
		b.WriteString(out.KernelAmbience.StewardFocus)
		b.WriteString("\n")
	}
	if len(out.StandingDecisions) > 0 {
		b.WriteString("\nStanding Decisions:\n")
		for _, d := range out.StandingDecisions {
			exp := d.ExpiresAt
			if exp == "" {
				exp = "no-expiry"
			}
			fmt.Fprintf(b, "  * %s [%s] -> %s (expires: %s)\n", d.ID, d.ActionClass, d.Answer, exp)
		}
	}
	if len(out.Delegations) > 0 {
		b.WriteString("\nDelegations:\n")
		for _, d := range out.Delegations {
			fmt.Fprintf(b, "  * %s [%s] -> %s (to: %s)\n", d.ID, d.ActionClass, d.Answer, strings.Join(d.DelegatedTo, ", "))
		}
	}
	if out.OpenQuestionsCount > 0 {
		fmt.Fprintf(b, "\nOpen questions: %d (review with: %s)\n", out.OpenQuestionsCount, paths.CLIUsage("inbox", "list"))
	}
}

func writeWhatsNextTableGuidance(b *strings.Builder, out whatsNextOut) {
	if out.RemedyReport != nil && out.RemedyReport.TotalApplied > 0 {
		b.WriteString("\nPrecondition & Hygiene Auto-Remedy:\n")
		for _, o := range out.RemedyReport.Outcomes {
			if o.Applied {
				fmt.Fprintf(b, "  %s %s: %s\n", strutil.GlyphSuccess, o.Plan.Title, o.Detail)
			}
		}
	} else if len(out.RemedyRecipes) > 0 {
		b.WriteString("\nDeterministic Remedy Recipes:\n")
		for _, r := range out.RemedyRecipes {
			fmt.Fprintf(b, "  • %s\n", r)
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
}

func writeWhatsNextTableCorrespondence(b *strings.Builder, out whatsNextOut) {
	if out.Correspondence == nil {
		return
	}
	b.WriteString("\nCorrespondence (seat):\n")
	if out.Correspondence.SkipReason != "" {
		if out.Correspondence.SkipReason == "agent_id_required" {
			fmt.Fprintf(b, "  skip: %s (pass --agent-id claude-code or set %s)\n", out.Correspondence.SkipReason, zqkenv.AgentID().Name())
		} else {
			fmt.Fprintf(b, "  skip: %s\n", out.Correspondence.SkipReason)
		}
		return
	}
	fmt.Fprintf(b, "  agent_id=%s persona_id=%s hint=%s\n", out.Correspondence.AgentID, out.Correspondence.PersonaID, out.Correspondence.NextActionHint)
	fmt.Fprintf(b, "  inbox_unacked: %d  outbox_awaiting_peer_ack: %d  registered_callbacks: %d\n", len(out.Correspondence.InboxUnacked), len(out.Correspondence.OutboxAwaitingPeerAck), len(out.Correspondence.RegisteredCallbacks))
	if out.Correspondence.ActiveAgentTask != nil {
		fmt.Fprintf(b, "  active_agent_task: %s [%s] %s\n", out.Correspondence.ActiveAgentTask.ID, out.Correspondence.ActiveAgentTask.Status, out.Correspondence.ActiveAgentTask.Title)
	}
	for _, item := range out.Correspondence.InboxUnacked {
		fmt.Fprintf(b, "  inbox: %s %s\n", item.EventID, item.Summary)
	}
	for _, a := range out.Correspondence.RegisteredCallbacks {
		fmt.Fprintf(b, "  await: %s event=%s action=%s\n", a.ID, a.EventID, a.Action)
	}
}

func writeWhatsNextTableDelegations(b *strings.Builder, out whatsNextOut) {
	if len(out.SignedDelegations) == 0 {
		return
	}
	b.WriteString("\nDelegations (seat authority):\n")
	for _, d := range out.SignedDelegations {
		target := d.DelegateSeat
		if target == "" {
			target = d.DelegatePersona
		}
		fmt.Fprintf(b, "  - %s [%s] verified=%v delegator=%s delegate=%s allow=%s",
			d.ID, d.Status, d.Verified, d.Delegator, target, strings.Join(d.AllowedInstructionClasses, ","))
		if len(d.Exclusions) > 0 {
			fmt.Fprintf(b, " exclude=%s", strings.Join(d.Exclusions, ","))
		}
		if d.ExpiresAt != nil {
			fmt.Fprintf(b, " expires=%s", d.ExpiresAt.UTC().Format(time.RFC3339))
		}
		b.WriteString("\n")
	}
}

func compileWhatsNextDrive(out *whatsNextOut, ctx context.Context, sp workflowStorage, personaFlag string, personaIDs []string) {
	if out == nil {
		return
	}
	if out.Waiting && (out.Correspondence == nil || len(out.Correspondence.InboxUnacked) == 0) {
		out.GuidingStep = nil
		return
	}
	defer applyOpenBlockerDriveOverlay(out, ctx, sp)
	out.FillItem = whatsnext.CompileFillItem(out.KernelAmbience)
	ambience := buildDriveAmbience(out)
	event := interactionpolicy.ClassifyAmbience(ambience)
	if event == "" {
		return
	}

	sec := pkgctx.GetSecurityContext(ctx)
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}
	persona := loadDrivePersona(ctx, sp, sec, personaFlag, personaIDs)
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

	drive, hint := applyDriveEventOverrides(out, event, ambience.Planned, ambience.OutboxAwaiting, res.Step.GuidingStep, res.Step.CommandHint)
	out.GuidingStep = &whatsNextGuidingStep{
		Event:       res.Event,
		PolicyID:    policyID,
		GuidingStep: drive,
		CommandHint: hint,
		Hydrated:    hydrated,
	}
}

func applyOpenBlockerDriveOverlay(out *whatsNextOut, ctx context.Context, sp workflowStorage) {
	if out == nil {
		return
	}
	if len(out.OpenBlockerIDs) == 0 && sp != nil && out.PriorityPlan != nil {
		_, out.OpenBlockerIDs = openBlockerAffectedBacklog(ctx, sp, out.PriorityPlan.ID)
	}
	overlayOpenBlockerGuidingStep(out)
}

func buildDriveAmbience(out *whatsNextOut) interactionpolicy.Ambience {
	var planned, inProgress, exploring, validated int
	if out.BacklogCountsByStatus != nil {
		planned = out.BacklogCountsByStatus["planned"]
		inProgress = out.BacklogCountsByStatus["in_progress"]
		exploring = out.BacklogCountsByStatus["exploring"]
		validated = out.BacklogCountsByStatus["validated"]
	}
	var inbox, outbox int
	if out.Correspondence != nil {
		inbox = len(out.Correspondence.InboxUnacked)
		outbox = len(out.Correspondence.OutboxAwaitingPeerAck)
	}
	planStatus := ""
	if out.PriorityPlan != nil {
		planStatus = out.PriorityPlan.Status
	}
	var branchAhead, branchBehind int
	if out.KernelAmbience != nil {
		branchAhead = out.KernelAmbience.BranchAhead
		branchBehind = out.KernelAmbience.BranchBehind
	}
	return interactionpolicy.Ambience{
		Planned:        planned,
		InProgress:     inProgress,
		Exploring:      exploring,
		Validated:      validated,
		PlanStatus:     planStatus,
		InboxUnacked:   inbox,
		OutboxAwaiting: outbox,
		BranchAhead:    branchAhead,
		BranchBehind:   branchBehind,
	}
}

func loadDrivePersona(ctx context.Context, sp workflowStorage, sec *pkgctx.SecurityContext, personaFlag string, personaIDs []string) map[string]any {
	personaRef := personaFlag
	if personaRef == "" && len(personaIDs) > 0 {
		personaRef = personaIDs[0]
	}
	if personaRef == "" {
		personaRef = strings.TrimSpace(zqkenv.Persona().Get())
	}
	if personaRef == "" || sp == nil {
		return nil
	}
	obj, err := sp.Read(ctx, sec, personaRef)
	if err != nil {
		return nil
	}
	return obj
}

func applyDriveEventOverrides(out *whatsNextOut, event string, planned, outbox int, drive, hint string) (string, string) {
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
	return drive, hint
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
