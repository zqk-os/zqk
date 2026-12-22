package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/brand"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const (
	defaultMarkerFilename             = "cap_loop_active"
	defaultContinuationBudgetFilename = "continuation_budget.json"
	continuationBudgetPrefix          = "continuation_budget_"
	continuationBudgetSuffix          = ".json"
	maxCursorCooldownSleep            = 30 * time.Second
	defaultMaxContinuations           = 5
	envMaxContinuations               = "ZQK_CAP_MAX_CONTINUATIONS"
	steeringSummaryFmt                = "- [%s from %s]: %s"
	steeringNudgeFmt                  = " Pending steering inbox (%d unacked message(s)):\n%s."

	vendorClaudeCode  = "claude_code"
	vendorClaude      = "claude"
	vendorAntigravity = "antigravity"
	vendorCursor      = "cursor"
	vendorWindsurf    = "windsurf"
	vendorCascade     = "cascade"
	vendorCline       = "cline"
	vendorRoo         = "roo"
	vendorGeneric     = "generic"

	decisionContinue = "continue"
	decisionAllow    = "allow"
	decisionBlock    = "block"

	budgetReasonStopHookActive  = "stop_hook_active"
	budgetReasonOperatorEngaged = "operator_engaged"
	budgetReasonGateDisabled    = "cap_gate_disabled"
	budgetReasonBudgetExhausted = "budget_exhausted"
	budgetReasonCooldownActive  = "cooldown_active"
	budgetReasonNoDrive         = "no_drive"
	budgetReasonContinued       = "continued"
	budgetReasonSubagentStop    = "subagent_stop"
)

var continuationPolicyIDPattern = regexp.MustCompile(`\bPOL-[A-Z0-9]+(?:-[A-Z0-9]+)*\b`)

type continuationHookInput struct {
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
	SessionID      string `json:"session_id"`
	ParentAgentID  string `json:"parent_agent_id"`
}

type continuationHookOutput struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

type continuationBudgetState struct {
	ConsecutiveContinuations int    `json:"consecutive_continuations"`
	LastTimestamp            string `json:"last_timestamp"`
	LastDecision             string `json:"last_decision"`
	LastReason               string `json:"last_reason"`
	MaxContinuations         int    `json:"max_continuations"`
	AgentID                  string `json:"agent_id,omitempty"`
	Vendor                   string `json:"vendor,omitempty"`
}

type continuationHookOptions struct {
	ProjectRoot      string
	Vendor           string
	MarkerPath       string
	AgentID          string
	PersonaRef       string
	MaxContinuations int
	CooldownSeconds  int
	RequireGate      bool
	Now              func() time.Time
	Sleep            func(ctx context.Context, d time.Duration) error
}

func newContinuationHookCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookContinuationCommandBuilder(), &cobra.Command{
		RunE: withHookProcessor(func(cmd *cobra.Command, proc *cli.Processor, in io.Reader, out io.Writer, sec *pkgctx.SecurityContext) error {
			defer flushHookStreamTee()
			flags := cmd.Flags()
			vendor, err := flags.GetString("vendor")
			if err != nil {
				return err
			}
			marker, err := flags.GetString("marker")
			if err != nil {
				return err
			}
			agentID, err := flags.GetString("agent-id")
			if err != nil {
				return err
			}
			personaRef, err := flags.GetString("persona-ref")
			if err != nil {
				return err
			}
			maxContinuations, err := flags.GetInt("max-continuations")
			if err != nil {
				return err
			}
			if !flags.Changed("max-continuations") {
				maxContinuations = 0
			}
			cooldownSeconds, err := flags.GetInt("cooldown")
			if err != nil {
				return err
			}
			requireGate, err := flags.GetBool("require-gate")
			if err != nil {
				return err
			}
			markerPath := marker
			if markerPath == "" {
				markerPath = filepath.Join(proc.ProjectRoot(), paths.ProjectDataDir, "state", defaultMarkerFilename)
			}
			return runContinuationHookWithOptions(proc.OperationContext(), sec, proc.Storage(), continuationHookOptions{
				ProjectRoot:      proc.ProjectRoot(),
				Vendor:           vendor,
				MarkerPath:       markerPath,
				AgentID:          agentID,
				PersonaRef:       personaRef,
				MaxContinuations: maxContinuations,
				CooldownSeconds:  cooldownSeconds,
				RequireGate:      requireGate,
			}, in, out)
		}),
	})
	return cmd
}

func runContinuationHookWithDeps(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	vendor string,
	markerPath string,
	agentID string,
	personaRef string,
	in io.Reader,
	out io.Writer,
) error {
	return runContinuationHookWithOptions(ctx, sec, sp, continuationHookOptions{
		ProjectRoot: projectRoot,
		Vendor:      vendor,
		MarkerPath:  markerPath,
		AgentID:     agentID,
		PersonaRef:  personaRef,
	}, in, out)
}

func runContinuationHookWithOptions(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	opts continuationHookOptions,
	in io.Reader,
	out io.Writer,
) error {
	start := time.Now()
	normalizedVendor, err := normalizeContinuationVendor(opts.Vendor)
	if err != nil {
		return err
	}

	var (
		sessionID    string
		decision     string
		reason       string
		budgetReason string
		capActive    bool
		planInfo     string
		inboxN       int
		outboxAwaitN int
	)
	defer func() {
		var meta map[string]any
		if observer.IsStreamObserverEnabled(opts.ProjectRoot) {
			meta = map[string]any{
				"agent_id":        strings.TrimSpace(opts.AgentID),
				"cap_active":      capActive,
				"inbox_unacked":   inboxN,
				"outbox_awaiting": outboxAwaitN,
			}
			if budgetReason != "" {
				meta["budget_reason"] = budgetReason
			}
			if planInfo != "" {
				meta["plan_info"] = planInfo
			}
		}
		teeHookStreamEvent(opts.ProjectRoot, observer.StreamEvent{
			StreamEventCommon: observer.StreamEventCommon{
				Hook:     observer.StreamHookContinuation,
				Vendor:   normalizedVendor,
				Decision: decision,
				Reason:   reason,
				Metadata: meta,
			},
			SessionID:   sessionID,
			ProjectRoot: opts.ProjectRoot,
		}, start)
	}()

	emit := func(dec, rsn, bReason string) error {
		decision = dec
		reason = rsn
		budgetReason = bReason
		return emitContinuationDecision(out, normalizedVendor, dec, rsn)
	}

	rawInput, err := safeDrainInput(in)
	if err != nil {
		return err
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	nowStr := now.Format(time.RFC3339)

	maxCont := resolveMaxContinuations(opts.MaxContinuations)

	var hookIn continuationHookInput
	if len(bytes.TrimSpace(rawInput)) > 0 {
		_ = json.Unmarshal(rawInput, &hookIn)
		sessionID = strings.TrimSpace(hookIn.SessionID)
	}

	if strings.TrimSpace(hookIn.ParentAgentID) != "" {
		return emit(decisionAllow, budgetReasonSubagentStop, budgetReasonSubagentStop)
	}

	budgetSeat := strings.TrimSpace(opts.AgentID)
	if hookIn.StopHookActive {
		saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, continuationBudgetState{
			ConsecutiveContinuations: 0,
			LastTimestamp:            nowStr,
			LastDecision:             decisionAllow,
			LastReason:               budgetReasonStopHookActive,
			MaxContinuations:         maxCont,
			AgentID:                  budgetSeat,
			Vendor:                   normalizedVendor,
		})
		return emit(decisionAllow, "", budgetReasonStopHookActive)
	}

	var (
		gate        community.CAPGateState
		gatePresent bool
	)
	if strings.TrimSpace(opts.ProjectRoot) != "" {
		if gov, govErr := community.NewCAPGovernor(community.CAPGovernorOptions{
			ProjectRoot: opts.ProjectRoot,
			AgentID:     opts.AgentID,
			Vendor:      normalizedVendor,
		}); govErr == nil {
			if loaded, ok, loadErr := gov.LoadGateState(); loadErr == nil {
				gate = loaded
				gatePresent = ok
			}
		}
	}

	if gatePresent && gate.OperatorEngaged {
		saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, continuationBudgetState{
			ConsecutiveContinuations: 0,
			LastTimestamp:            nowStr,
			LastDecision:             decisionAllow,
			LastReason:               budgetReasonOperatorEngaged,
			MaxContinuations:         maxCont,
			AgentID:                  budgetSeat,
			Vendor:                   normalizedVendor,
		})
		return emit(decisionAllow, "", budgetReasonOperatorEngaged)
	}

	if opts.RequireGate && (!gatePresent || !gate.Enabled) {
		saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, continuationBudgetState{
			ConsecutiveContinuations: 0,
			LastTimestamp:            nowStr,
			LastDecision:             decisionAllow,
			LastReason:               budgetReasonGateDisabled,
			MaxContinuations:         maxCont,
			AgentID:                  budgetSeat,
			Vendor:                   normalizedVendor,
		})
		return emit(decisionAllow, "", budgetReasonGateDisabled)
	}

	markerPath := opts.MarkerPath
	if markerPath == "" && opts.ProjectRoot != "" {
		markerPath = filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, "state", defaultMarkerFilename)
	}

	capActive = markerExists(markerPath)
	planStatus := ""
	planTitle := ""
	if sp != nil {
		planInfo, planStatus, planTitle = executionFacingPlanDetails(ctx, sec, sp)
		if planInfo != "" {
			capActive = true
		} else if !capActive {
			capActive = hasExecutionFacingPlan(ctx, sec, sp)
		}
	}

	targetAgentID := resolveContinuationSeatID(opts.ProjectRoot, opts.AgentID)
	var steeringNudge string
	if targetAgentID != "" && opts.ProjectRoot != "" {
		seat := agentfeed.Seat{
			AgentID:    targetAgentID,
			PersonaRef: strings.TrimSpace(opts.PersonaRef),
		}
		if snap, loadErr := agentfeed.LoadCorrespondence(opts.ProjectRoot, seat, 5); loadErr == nil {
			inboxN = len(snap.InboxUnacked)
			outboxAwaitN = len(snap.OutboxAwaitingPeerAck)
			if inboxN > 0 {
				var msgSummaries []string
				for _, item := range snap.InboxUnacked {
					msgSummaries = append(msgSummaries, fmt.Sprintf(steeringSummaryFmt, item.EventType, item.FromAgentID, item.Summary))
				}
				steeringNudge = fmt.Sprintf(steeringNudgeFmt, inboxN, strings.Join(msgSummaries, "\n"))
			}
		}
	}

	exe := brand.ExecutableName()
	fillHint := ""
	planned, inProgress, exploring, validated := 0, 0, 0, 0
	branchAhead, branchBehind := 0, 0
	if opts.ProjectRoot != "" {
		amb := whatsnext.LoadKernelAmbience(opts.ProjectRoot)
		branchAhead = amb.BranchAhead
		branchBehind = amb.BranchBehind
		if fill := whatsnext.CompileFillItem(&amb); fill != nil {
			fillHint = strings.TrimSpace(fill.CommandHint)
			if strings.Contains(fillHint, "autofix dangling") {
				fillHint = exe + " system kernel-integrity heal-dangling --apply"
			}
		}
	}
	if sp != nil {
		planned, inProgress, exploring, validated = loadBacklogStatusCounts(ctx, sec, sp)
	}

	// Gated Stop hook: when there is no active/in_progress priority plan and no
	// open/planned backlog items (runway depth 0), a fresh cap_loop_active marker
	// must NOT force continuation — allow the turn to end cleanly.
	if opts.RequireGate && sp != nil && planInfo == "" && (planned+inProgress+exploring+validated) == 0 {
		capActive = false
	}

	ev := interactionpolicy.ClassifyAmbience(interactionpolicy.Ambience{
		InboxUnacked:   inboxN,
		OutboxAwaiting: outboxAwaitN,
		Planned:        planned,
		InProgress:     inProgress,
		Exploring:      exploring,
		Validated:      validated,
		PlanStatus:     planStatus,
		BranchAhead:    branchAhead,
		BranchBehind:   branchBehind,
	})
	res := interactionpolicy.Evaluate(nil, ev)
	step := ""
	hint := ""
	pol := ""
	if res.Matched && res.Step != nil {
		step = res.Step.GuidingStep
		hint = res.Step.CommandHint
		if policyExistsInStorage(ctx, sec, sp, res.Step.PolicyID) {
			pol = res.Step.PolicyID
		}
	}
	if containsNonCommunityContinuationPhrase(step) {
		step = communityContinuationGuidance(exe)
	}
	if containsNonCommunityContinuationPhrase(hint) {
		hint = exe + " workflow whats-next"
	}
	if containsNonCommunityContinuationPhrase(fillHint) {
		fillHint = ""
	}

	gut := interactionpolicy.CompileProductDeltaGutCheck(interactionpolicy.ProductDeltaSignals{
		LeadTitleTheater: interactionpolicy.TitleLooksLikeResidualTheater(planTitle),
	})
	drive := interactionpolicy.CompileTurnContinue(interactionpolicy.TurnContinueInput{
		InboxUnacked:          inboxN,
		OutboxAwaitingPeerAck: outboxAwaitN,
		GuidingEvent:          ev,
		GuidingStep:           step,
		CommandHint:           hint,
		PolicyID:              pol,
		CapLoopActive:         capActive,
		SteeringNudge:         steeringNudge,
		FillItemCommandHint:   fillHint,
		GutCheck:              gut,
	})
	if !drive.Continue {
		saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, continuationBudgetState{
			ConsecutiveContinuations: 0,
			LastTimestamp:            nowStr,
			LastDecision:             decisionAllow,
			LastReason:               budgetReasonNoDrive,
			MaxContinuations:         maxCont,
			AgentID:                  budgetSeat,
			Vendor:                   normalizedVendor,
		})
		return emit(decisionAllow, "", budgetReasonNoDrive)
	}

	budget := loadContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat)
	if opts.CooldownSeconds > 0 && budget.LastDecision == decisionContinue && budget.LastTimestamp != "" {
		if lastTS, parseErr := time.Parse(time.RFC3339, budget.LastTimestamp); parseErr == nil {
			cooldownDur := time.Duration(opts.CooldownSeconds) * time.Second
			elapsed := now.Sub(lastTS)
			if elapsed >= 0 && elapsed < cooldownDur {
				// On Cursor stop hooks with an armed CAP gate, returning {} once permanently
				// terminates the autonomous loop until a human sends a message (GH-3025).
				// Sleep out the bounded remaining cooldown and continue instead of halting.
				if normalizedVendor == vendorCursor && opts.RequireGate && gatePresent && gate.Enabled && !gate.OperatorEngaged {
					remaining := cooldownDur - elapsed
					if remaining > maxCursorCooldownSleep {
						remaining = maxCursorCooldownSleep
					}
					sleepFn := opts.Sleep
					if sleepFn == nil {
						sleepFn = sleepWithContext
					}
					if sleepErr := sleepFn(ctx, remaining); sleepErr != nil {
						return sleepErr
					}
					now = nowFn().UTC()
					nowStr = now.Format(time.RFC3339)
				} else {
					budget.LastTimestamp = nowStr
					budget.LastDecision = decisionAllow
					budget.LastReason = budgetReasonCooldownActive
					budget.MaxContinuations = maxCont
					budget.AgentID = budgetSeat
					budget.Vendor = normalizedVendor
					saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, budget)
					return emit(decisionAllow, "", budgetReasonCooldownActive)
				}
			}
		}
	}

	if budget.ConsecutiveContinuations >= maxCont {
		saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, continuationBudgetState{
			ConsecutiveContinuations: 0,
			LastTimestamp:            nowStr,
			LastDecision:             decisionAllow,
			LastReason:               budgetReasonBudgetExhausted,
			MaxContinuations:         maxCont,
			AgentID:                  budgetSeat,
			Vendor:                   normalizedVendor,
		})
		return emit(decisionAllow, "", budgetReasonBudgetExhausted)
	}

	budget.ConsecutiveContinuations++
	budget.LastTimestamp = nowStr
	budget.LastDecision = decisionContinue
	budget.LastReason = budgetReasonContinued
	budget.MaxContinuations = maxCont
	budget.AgentID = budgetSeat
	budget.Vendor = normalizedVendor
	saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, budget)

	outReason := sanitizeContinuationReason(ctx, sec, sp, drive.Message, planInfo, steeringNudge, capActive, exe)
	return emit(decisionContinue, outReason, budgetReasonContinued)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return concurrency.SleepContext(ctx, d)
}

func sanitizeContinuationSeatToken(seatID string) string {
	trimmed := strings.TrimSpace(seatID)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	sanitized := strings.Trim(b.String(), "_")
	if sanitized == "" {
		return ""
	}
	return sanitized
}

func resolveMaxContinuations(flagVal int) int {
	if flagVal > 0 {
		return flagVal
	}
	if raw := strings.TrimSpace(os.Getenv(envMaxContinuations)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultMaxContinuations
}

func continuationBudgetPath(projectRoot string) string {
	return continuationBudgetPathForSeat(projectRoot, "")
}

func continuationBudgetPathForSeat(projectRoot, seatID string) string {
	if token := sanitizeContinuationSeatToken(seatID); token != "" {
		return filepath.Join(projectRoot, paths.ProjectDataDir, "state", continuationBudgetPrefix+token+continuationBudgetSuffix)
	}
	return filepath.Join(projectRoot, paths.ProjectDataDir, "state", defaultContinuationBudgetFilename)
}

func loadContinuationBudget(projectRoot string) continuationBudgetState {
	return loadContinuationBudgetForSeat(projectRoot, "")
}

func loadContinuationBudgetForSeat(projectRoot, seatID string) continuationBudgetState {
	if strings.TrimSpace(projectRoot) == "" {
		return continuationBudgetState{}
	}
	data, err := fileutil.ReadFile(continuationBudgetPathForSeat(projectRoot, seatID))
	if err != nil {
		return continuationBudgetState{}
	}
	var st continuationBudgetState
	if err := json.Unmarshal(data, &st); err != nil {
		return continuationBudgetState{}
	}
	return st
}

func saveContinuationBudget(projectRoot string, st continuationBudgetState) {
	saveContinuationBudgetForSeat(projectRoot, "", st)
}

func saveContinuationBudgetForSeat(projectRoot, seatID string, st continuationBudgetState) {
	if strings.TrimSpace(projectRoot) == "" {
		return
	}
	budgetPath := continuationBudgetPathForSeat(projectRoot, seatID)
	if err := fileutil.MkdirAll(filepath.Dir(budgetPath), paths.DirPerm755); err != nil {
		return
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = fileutil.WriteFileAtomic(budgetPath, append(data, '\n'), paths.FilePerm600)
}

func policyExistsInStorage(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, policyID string) bool {
	id := strings.TrimSpace(policyID)
	if sp == nil || id == "" {
		return false
	}
	obj, err := sp.Read(ctx, sec, id)
	return err == nil && obj != nil
}

func communityContinuationGuidance(exe string) string {
	return fmt.Sprintf("Query `%s workflow whats-next`, review `%s object list backlog_item`, and verify kernel health with `%s system check` to advance without idling.", exe, exe, exe)
}

func containsNonCommunityContinuationPhrase(s string) bool {
	low := strings.ToLower(s)
	for _, phrase := range []string{
		"swarm-init",
		"swarm init",
		"orchestrate_plan",
		"advance fill_item",
		"absorb peer lands",
		"gen-trace-pipeline",
		"seat-worker/scheduler",
		"process-admin",
		"align-latest.json",
		"anti-piecemeal",
		"hand off batch",
	} {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	return false
}

func sanitizeContinuationReason(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	reason string,
	planInfo string,
	steeringNudge string,
	capActive bool,
	exe string,
) string {
	out := reason
	if containsNonCommunityContinuationPhrase(out) {
		out = communityContinuationGuidance(exe)
		if n := strings.TrimSpace(steeringNudge); n != "" {
			out += " " + n
		}
		if capActive {
			out = "CONTINUOUS AUTONOMOUS PROGRESSION (CAP LOOP): " + out
		}
	}

	out = continuationPolicyIDPattern.ReplaceAllStringFunc(out, func(match string) string {
		if policyExistsInStorage(ctx, sec, sp, match) {
			return match
		}
		return ""
	})
	out = strings.ReplaceAll(out, " ()", "")
	out = strings.ReplaceAll(out, "()", "")
	out = strings.ReplaceAll(out, "CAP LOOP): : ", "CAP LOOP): ")
	out = strings.TrimLeft(out, ": ")
	out = strings.TrimSpace(out)

	if planInfo != "" && !strings.Contains(out, planInfo) {
		out = planInfo + ". " + out
	}
	return paths.RewriteCanonicalCLIInvocations(out)
}

func normalizeContinuationVendor(vendor string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(vendor))
	switch v {
	case vendorClaudeCode, vendorClaude:
		return vendorClaudeCode, nil
	case vendorAntigravity, vendorCursor, vendorWindsurf, vendorCascade, vendorCline, vendorRoo, vendorGeneric:
		return v, nil
	default:
		return "", fmt.Errorf("unsupported continuation hook vendor %q (supported: %s, %s, %s, %s, %s, %s, %s, %s, %s)",
			vendor, vendorClaudeCode, vendorClaude, vendorAntigravity, vendorCursor, vendorWindsurf, vendorCascade, vendorCline, vendorRoo, vendorGeneric)
	}
}

func hasExecutionFacingPlan(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) bool {
	return executionFacingPlanInfo(ctx, sec, sp) != ""
}

func executionFacingPlanInfo(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) string {
	info, _, _ := executionFacingPlanDetails(ctx, sec, sp)
	return info
}

func executionFacingPlanDetails(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) (info string, status string, title string) {
	for _, st := range []string{objects.ObjectStatusInProgress, objects.ObjectStatusActive} {
		filter := storage.ListFilter{
			Kind: objects.KindPriorityPlan,
			Filters: map[string]any{
				objects.FieldKeyStatus: st,
			},
		}
		res, err := sp.List(ctx, sec, nil, filter)
		if err != nil || len(res.Objects) == 0 {
			continue
		}
		first := res.Objects[0]
		pID, _ := first[objects.FieldKeyID].(string)
		pTitle, _ := first[objects.FieldKeyTitle].(string)
		pID = strings.TrimSpace(pID)
		pTitle = strings.TrimSpace(pTitle)
		if pID == "" {
			continue
		}
		if pTitle == "" {
			return pID, st, ""
		}
		return fmt.Sprintf("Active plan in progress: %s (%s)", pTitle, pID), st, pTitle
	}
	return "", "", ""
}

func loadBacklogStatusCounts(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) (planned, inProgress, exploring, validated int) {
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindBacklogItem})
	if err != nil {
		return 0, 0, 0, 0
	}
	for _, obj := range res.Objects {
		st, _ := obj[objects.FieldKeyStatus].(string)
		switch strings.TrimSpace(st) {
		case "planned":
			planned++
		case "in_progress":
			inProgress++
		case "exploring":
			exploring++
		case "validated":
			validated++
		}
	}
	return planned, inProgress, exploring, validated
}

func resolveContinuationSeatID(projectRoot, agentID string) string {
	if id := strings.TrimSpace(agentID); id != "" {
		return id
	}
	if id := strings.TrimSpace(os.Getenv("ZQK_AGENT_ID")); id != "" {
		return id
	}
	if id := strings.TrimSpace(os.Getenv("ZQK_SEAT_ID")); id != "" {
		return id
	}
	if projectRoot != "" {
		if id := strings.TrimSpace(agentfeed.CoordinatorSeatID(projectRoot)); id != "" {
			return id
		}
		if id := strings.TrimSpace(agentfeed.WorkerSeatID(projectRoot)); id != "" {
			return id
		}
	}
	return "coordinator"
}

// emitContinuationDecision maps the generic continue/allow decision onto vendor
// host contracts. Cursor stop hooks require followup_message (not decision/message).
// Claude Code Stop hooks emit {"decision":"block","reason":...} to keep going
// and empty stdout (exit 0) to allow stopping.
func emitContinuationDecision(out io.Writer, vendor string, decision string, reason string) error {
	v, err := normalizeContinuationVendor(vendor)
	if err != nil {
		return err
	}
	switch v {
	case vendorClaudeCode:
		if decision != decisionContinue {
			return nil
		}
		output := map[string]any{"decision": decisionBlock}
		if reason != "" {
			output["reason"] = reason
		}
		return encodeJSON(out, output)
	case vendorCursor:
		// Cursor Agent `stop` hook: empty object ends the turn; followup_message
		// is auto-submitted as the next user message (host specialization only).
		if decision != decisionContinue || strings.TrimSpace(reason) == "" {
			return encodeJSON(out, map[string]any{})
		}
		return encodeJSON(out, map[string]any{
			"followup_message":   reason,
			"additional_context": reason,
		})
	case vendorWindsurf, vendorCascade:
		output := map[string]any{"decision": decision}
		if reason != "" {
			output["reason"] = reason
			output["explanation"] = reason
		}
		return encodeJSON(out, output)
	case vendorCline, vendorRoo:
		output := map[string]any{"decision": decision}
		if reason != "" {
			output["reason"] = reason
		}
		return encodeJSON(out, output)
	case vendorAntigravity, vendorGeneric:
		output := continuationHookOutput{
			Decision: decision,
			Reason:   reason,
		}
		return encodeJSON(out, output)
	default:
		return fmt.Errorf("unsupported continuation hook vendor %q", vendor)
	}
}

func encodeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func markerExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := fileutil.Stat(path)
	return err == nil
}
