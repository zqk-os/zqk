package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqksession"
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

	vendorClaudeCode = "claude_code"
	vendorCursor     = "cursor"
	vendorWindsurf   = "windsurf"
	vendorCascade    = "cascade"
	vendorCline      = "cline"
	vendorRoo        = "roo"
	vendorGeneric    = "generic"
	vendorGrokBuild  = "grok_build"

	decisionContinue = "continue"
	decisionAllow    = "allow"
	decisionBlock    = "block"

	budgetReasonStopHookActive  = "stop_hook_active"
	budgetReasonOperatorEngaged = "operator_engaged"
	budgetReasonGateDisabled    = "cap_gate_disabled"
	budgetReasonBudgetExhausted = "budget_exhausted"
	budgetReasonCooldownActive  = "cooldown_active"
	budgetReasonNoDrive         = "no_drive"
	budgetReasonWaiting         = "waiting"
	budgetReasonUnchangedState  = "unchanged_state"
	budgetReasonContinued       = "continued"
	budgetReasonSubagentStop    = "subagent_stop"
)

var continuationPolicyIDPattern = regexp.MustCompile(`\bPOL-[A-Z0-9]+(?:-[A-Z0-9]+)*\b`)

type continuationHookInput struct {
	HookEventName       string `json:"hook_event_name"`
	StopHookActive      bool   `json:"stop_hook_active"`
	StopHookActiveCamel bool   `json:"stopHookActive"`
	SessionID           string `json:"session_id"`
	ParentAgentID       string `json:"parent_agent_id"`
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
	LastStateHash            string `json:"last_state_hash,omitempty"`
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
	RawOutput        bool
	Now              func() time.Time
	Sleep            func(ctx context.Context, d time.Duration) error
}

func newContinuationHookCmd() *cobra.Command {
	var rawOutput bool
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
				RawOutput:        rawOutput,
			}, in, out)
		}),
	})
	ensureClaudeCodeRawOutputFlag(cmd, &rawOutput)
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

type continuationSignals struct {
	capActive     bool
	planInfo      string
	planStatus    string
	planTitle     string
	inboxN        int
	outboxAwaitN  int
	steeringNudge string
	fillHint      string
	planned       int
	inProgress    int
	exploring     int
	validated     int
	branchAhead   int
	branchBehind  int
	waiting       bool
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
	normalizedVendor := normalizeContinuationVendor(opts.Vendor)

	var (
		sessionID        string
		decision         string
		reason           string
		budgetReason     string
		signals          continuationSignals
		signalsCollected bool
		gateLoaded       bool
		operatorEngaged  bool
	)
	defer func() {
		if observer.IsStreamObserverEnabled(opts.ProjectRoot) {
			if !gateLoaded {
				if g, ok := loadContinuationGateState(opts, normalizedVendor); ok {
					operatorEngaged = g.OperatorEngaged
				}
			}
			if !signalsCollected && sp != nil {
				signals.planned, signals.inProgress, signals.exploring, signals.validated = loadBacklogStatusCounts(ctx, sec, sp)
			}
		}
		emitContinuationHookTelemetry(opts, normalizedVendor, sessionID, decision, reason, budgetReason, signals, operatorEngaged, start)
	}()

	emit := func(dec, rsn, bReason string) error {
		decision = dec
		reason = rsn
		budgetReason = bReason
		return emitContinuationDecisionWithOptions(out, normalizedVendor, dec, rsn, opts.RawOutput)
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

	hookIn := parseContinuationHookInput(rawInput)
	sessionID = strings.TrimSpace(hookIn.SessionID)
	if strings.TrimSpace(hookIn.ParentAgentID) != "" {
		return emit(decisionAllow, budgetReasonSubagentStop, budgetReasonSubagentStop)
	}

	explicitSeat := strings.TrimSpace(opts.AgentID)
	seatRes := applyContinuationSeatResolution(&opts, hookIn.SessionID)
	if seatRes.Ambiguous {
		return emit(decisionContinue, "Refusing ambiguous seat resolution: "+seatRes.AmbiguityReason, "ambiguous_seat_binding")
	}

	budgetSeat := explicitSeat
	if budgetSeat == "" && !strings.HasPrefix(seatRes.Source, "default:") {
		budgetSeat = strings.TrimSpace(seatRes.AgentID)
	}
	gate, gatePresent := loadContinuationGateState(opts, normalizedVendor)
	gateLoaded = true
	operatorEngaged = gatePresent && gate.OperatorEngaged
	if earlyDecision, earlyReason, earlyBudget, stop := evaluateContinuationPreChecks(
		opts, normalizedVendor, budgetSeat, nowStr, maxCont, now, hookIn, seatRes, gate, gatePresent,
	); stop {
		return emit(earlyDecision, earlyReason, earlyBudget)
	}

	reasonOut, budgetReasonOut, err := evaluateContinuationSignalsAndBudget(
		ctx, sec, sp, opts, normalizedVendor, budgetSeat, maxCont, gate, gatePresent, nowFn, now, nowStr, &signals, &signalsCollected,
	)
	if err != nil {
		return err
	}
	if reasonOut == "" {
		return emit(decisionAllow, "", budgetReasonOut)
	}
	return emit(decisionContinue, reasonOut, budgetReasonOut)
}

func applyContinuationSeatResolution(opts *continuationHookOptions, hostSessionID string) zqksession.SeatResolution {
	seatRes := resolveContinuationSeatWithSession(opts.ProjectRoot, opts.AgentID, hostSessionID)
	if seatRes.Ambiguous {
		return seatRes
	}
	// Preserve empty opts.AgentID when only the default fallback seat matched so
	// un-seated callers continue using the legacy continuation_budget.json file.
	if !strings.HasPrefix(seatRes.Source, "default:") {
		if strings.TrimSpace(opts.AgentID) == "" && seatRes.AgentID != "" {
			opts.AgentID = seatRes.AgentID
		}
		if strings.TrimSpace(opts.PersonaRef) == "" && seatRes.PersonaRef != "" {
			opts.PersonaRef = seatRes.PersonaRef
		}
	}
	return seatRes
}

func evaluateContinuationPreChecks(
	opts continuationHookOptions,
	normalizedVendor, budgetSeat, nowStr string,
	maxCont int,
	now time.Time,
	hookIn continuationHookInput,
	seatRes zqksession.SeatResolution,
	gate community.CAPGateState,
	gatePresent bool,
) (string, string, string, bool) {
	if hookIn.StopHookActive && !grokCAPContinuesOnStopHookActive(normalizedVendor, gate, gatePresent) {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonStopHookActive, maxCont, normalizedVendor)
		return decisionAllow, "", budgetReasonStopHookActive, true
	}
	if earlyReason, stop := evaluateContinuationGateEarlyStop(opts, gate, gatePresent); stop {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, earlyReason, maxCont, normalizedVendor)
		return decisionAllow, "", earlyReason, true
	}
	waitSeat := seatRes.AgentID
	if waitSeat == "" {
		waitSeat = resolveContinuationSeatID(opts.ProjectRoot, opts.AgentID)
	}
	if agentfeed.HasLiveSeatWait(opts.ProjectRoot, waitSeat, now) {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonWaiting, maxCont, normalizedVendor)
		return decisionAllow, "", budgetReasonWaiting, true
	}
	return "", "", "", false
}

func evaluateContinuationSignalsAndBudget(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	opts continuationHookOptions,
	normalizedVendor, budgetSeat string,
	maxCont int,
	gate community.CAPGateState,
	gatePresent bool,
	nowFn func() time.Time,
	now time.Time,
	nowStr string,
	signals *continuationSignals,
	signalsCollected *bool,
) (string, string, error) {
	exe := brand.ExecutableName()
	*signals = collectContinuationSignalsWithNow(ctx, sec, sp, opts, exe, now)
	*signalsCollected = true
	if signals.waiting && signals.inboxN == 0 {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonWaiting, maxCont, normalizedVendor)
		return "", budgetReasonWaiting, nil
	}
	drive := evaluateContinuationDrive(ctx, sec, sp, *signals, exe)
	if !drive.Continue {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonNoDrive, maxCont, normalizedVendor)
		return "", budgetReasonNoDrive, nil
	}
	stateHash := computeContinuationStateHash(*signals, drive)
	if isContinuationStateUnchangedAndIdle(opts.ProjectRoot, budgetSeat, opts.CooldownSeconds, now, *signals, stateHash) {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonUnchangedState, maxCont, normalizedVendor)
		return "", budgetReasonUnchangedState, nil
	}

	allowReason, contErr := applyContinuationCooldownAndBudget(
		ctx, opts, normalizedVendor, budgetSeat, maxCont, gate, gatePresent, nowFn, now, nowStr, stateHash,
	)
	if contErr != nil {
		return "", "", contErr
	}
	if allowReason != "" {
		return "", allowReason, nil
	}

	outReason := sanitizeContinuationReason(ctx, sec, sp, drive.Message, signals.planInfo, signals.steeringNudge, signals.capActive, exe)
	return outReason, budgetReasonContinued, nil
}

func emitContinuationHookTelemetry(
	opts continuationHookOptions,
	normalizedVendor, sessionID, decision, reason, budgetReason string,
	signals continuationSignals,
	operatorEngaged bool,
	start time.Time,
) {
	var meta map[string]any
	if observer.IsStreamObserverEnabled(opts.ProjectRoot) {
		readyWorkCount := signals.planned + signals.inProgress + signals.exploring + signals.validated
		meta = map[string]any{
			"agent_id":         strings.TrimSpace(opts.AgentID),
			"cap_active":       signals.capActive,
			"operator_engaged": operatorEngaged,
			"ready_work_count": readyWorkCount,
			"inbox_unacked":    signals.inboxN,
			"outbox_awaiting":  signals.outboxAwaitN,
		}
		if budgetReason != "" {
			meta["budget_reason"] = budgetReason
		}
		if signals.planInfo != "" {
			meta["plan_info"] = signals.planInfo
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
}

func parseContinuationHookInput(rawInput []byte) continuationHookInput {
	var hookIn continuationHookInput
	if len(bytes.TrimSpace(rawInput)) == 0 {
		return hookIn
	}
	if err := json.Unmarshal(rawInput, &hookIn); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Debug("continuation hook failed to parse input JSON").
			WithError(err).
			Log()
	}
	if hookIn.StopHookActiveCamel {
		hookIn.StopHookActive = true
	}
	return hookIn
}

func resetContinuationBudget(projectRoot, seat, nowStr, reason string, maxCont int, vendor string) {
	saveContinuationBudgetForSeat(projectRoot, seat, continuationBudgetState{
		ConsecutiveContinuations: 0,
		LastTimestamp:            nowStr,
		LastDecision:             decisionAllow,
		LastReason:               reason,
		MaxContinuations:         maxCont,
		AgentID:                  seat,
		Vendor:                   vendor,
	})
}

func loadContinuationGateState(opts continuationHookOptions, normalizedVendor string) (community.CAPGateState, bool) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return community.CAPGateState{}, false
	}
	gov, govErr := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: opts.ProjectRoot,
		AgentID:     opts.AgentID,
		Vendor:      normalizedVendor,
	})
	if govErr != nil {
		return community.CAPGateState{}, false
	}
	loaded, ok, loadErr := gov.LoadGateState()
	if loadErr != nil {
		return community.CAPGateState{}, false
	}
	return loaded, ok
}

func evaluateContinuationGateEarlyStop(opts continuationHookOptions, gate community.CAPGateState, gatePresent bool) (string, bool) {
	if gatePresent && gate.OperatorEngaged {
		return budgetReasonOperatorEngaged, true
	}
	if opts.RequireGate && (!gatePresent || !gate.Enabled) {
		return budgetReasonGateDisabled, true
	}
	return "", false
}

func collectContinuationSignalsWithNow(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	opts continuationHookOptions,
	exe string,
	now time.Time,
) continuationSignals {
	markerPath := opts.MarkerPath
	if markerPath == "" && opts.ProjectRoot != "" {
		markerPath = filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, "state", defaultMarkerFilename)
	}

	sig := continuationSignals{capActive: markerExists(markerPath)}
	if sp != nil {
		sig.planInfo, sig.planStatus, sig.planTitle = executionFacingPlanDetails(ctx, sec, sp)
		if sig.planInfo != "" {
			sig.capActive = true
		} else if !sig.capActive {
			sig.capActive = hasExecutionFacingPlan(ctx, sec, sp)
		}
	}

	targetAgentID := resolveContinuationSeatID(opts.ProjectRoot, opts.AgentID)
	if targetAgentID != "" && opts.ProjectRoot != "" {
		seat := agentfeed.Seat{
			AgentID:    targetAgentID,
			PersonaRef: strings.TrimSpace(opts.PersonaRef),
		}
		if snap, loadErr := agentfeed.LoadCorrespondence(opts.ProjectRoot, seat, 5); loadErr == nil {
			sig.inboxN = len(snap.InboxUnacked)
			sig.outboxAwaitN = len(snap.OutboxAwaitingPeerAck)
			if sig.inboxN > 0 {
				var msgSummaries []string
				for _, item := range snap.InboxUnacked {
					msgSummaries = append(msgSummaries, fmt.Sprintf(steeringSummaryFmt, item.EventType, item.FromAgentID, item.Summary))
				}
				sig.steeringNudge = fmt.Sprintf(steeringNudgeFmt, sig.inboxN, strings.Join(msgSummaries, "\n"))
			}
		}
	}

	if opts.ProjectRoot != "" {
		amb := whatsnext.LoadKernelAmbience(opts.ProjectRoot)
		sig.branchAhead = amb.BranchAhead
		sig.branchBehind = amb.BranchBehind
		if fill := whatsnext.CompileFillItem(&amb); fill != nil {
			sig.fillHint = strings.TrimSpace(fill.CommandHint)
			if strings.Contains(sig.fillHint, "autofix dangling") {
				sig.fillHint = exe + " system kernel-integrity heal-dangling --apply"
			}
		}
	}
	var liveWaitBLIs int
	if sp != nil {
		liveWaitObjs := agentfeed.LiveWaitObjectIDs(opts.ProjectRoot, now)
		sig.planned, sig.inProgress, sig.exploring, sig.validated, liveWaitBLIs = loadBacklogStatusCountsWithWaits(ctx, sec, sp, liveWaitObjs, now)
	}

	seatWaiting := agentfeed.HasLiveSeatWait(opts.ProjectRoot, targetAgentID, now)
	if sig.inboxN == 0 && (seatWaiting || (liveWaitBLIs > 0 && (sig.planned+sig.inProgress+sig.exploring+sig.validated) == 0)) {
		sig.waiting = true
		sig.capActive = false
	}

	// Gated Stop hook: when there is no active/in_progress priority plan and no
	// open/planned backlog items (runway depth 0), a fresh cap_loop_active marker
	// must NOT force continuation — allow the turn to end cleanly.
	if opts.RequireGate && sp != nil && sig.planInfo == "" && (sig.planned+sig.inProgress+sig.exploring+sig.validated) == 0 {
		sig.capActive = false
	}
	return sig
}

func evaluateContinuationDrive(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	sig continuationSignals,
	exe string,
) interactionpolicy.TurnContinue {
	ev := interactionpolicy.ClassifyAmbience(interactionpolicy.Ambience{
		InboxUnacked:   sig.inboxN,
		OutboxAwaiting: sig.outboxAwaitN,
		Planned:        sig.planned,
		InProgress:     sig.inProgress,
		Exploring:      sig.exploring,
		Validated:      sig.validated,
		PlanStatus:     sig.planStatus,
		BranchAhead:    sig.branchAhead,
		BranchBehind:   sig.branchBehind,
	})
	res := interactionpolicy.Evaluate(nil, ev)
	step, hint, pol := "", "", ""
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
	fillHint := sig.fillHint
	if containsNonCommunityContinuationPhrase(fillHint) {
		fillHint = ""
	}

	gut := interactionpolicy.CompileProductDeltaGutCheck(interactionpolicy.ProductDeltaSignals{
		LeadTitleTheater: interactionpolicy.TitleLooksLikeResidualTheater(sig.planTitle),
	})
	return interactionpolicy.CompileTurnContinue(interactionpolicy.TurnContinueInput{
		InboxUnacked:          sig.inboxN,
		OutboxAwaitingPeerAck: sig.outboxAwaitN,
		GuidingEvent:          ev,
		GuidingStep:           step,
		CommandHint:           hint,
		PolicyID:              pol,
		CapLoopActive:         sig.capActive,
		SteeringNudge:         sig.steeringNudge,
		FillItemCommandHint:   fillHint,
		GutCheck:              gut,
	})
}

func computeContinuationStateHash(sig continuationSignals, drive interactionpolicy.TurnContinue) string {
	payload := fmt.Sprintf(
		"inbox=%d|outbox=%d|planned=%d|in_progress=%d|exploring=%d|validated=%d|plan=%s|status=%s|steering=%s|cap=%t|msg=%s|cont=%t",
		sig.inboxN, sig.outboxAwaitN, sig.planned, sig.inProgress, sig.exploring, sig.validated,
		sig.planInfo, sig.planStatus, sig.steeringNudge, sig.capActive, drive.Message, drive.Continue,
	)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func isContinuationStateUnchangedAndIdle(projectRoot, budgetSeat string, cooldownSeconds int, now time.Time, sig continuationSignals, stateHash string) bool {
	if sig.inboxN > 0 || sig.planned > 0 || sig.inProgress > 0 || sig.validated > 0 || sig.planStatus == objects.ObjectStatusInProgress {
		return false
	}
	budget := loadContinuationBudgetForSeat(projectRoot, budgetSeat)
	if cooldownSeconds > 0 && budget.LastDecision == decisionContinue && budget.LastTimestamp != "" {
		if lastTS, err := time.Parse(time.RFC3339, budget.LastTimestamp); err == nil {
			if elapsed := now.Sub(lastTS); elapsed >= 0 && elapsed < time.Duration(cooldownSeconds)*time.Second {
				return false
			}
		}
	}
	return budget.LastDecision == decisionContinue && budget.LastStateHash != "" && budget.LastStateHash == stateHash
}

func applyContinuationCooldownAndBudget(
	ctx context.Context,
	opts continuationHookOptions,
	normalizedVendor, budgetSeat string,
	maxCont int,
	gate community.CAPGateState,
	gatePresent bool,
	nowFn func() time.Time,
	now time.Time,
	nowStr string,
	stateHash string,
) (string, error) {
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
						return "", sleepErr
					}
					nowStr = nowFn().UTC().Format(time.RFC3339)
				} else {
					budget.LastTimestamp = nowStr
					budget.LastDecision = decisionAllow
					budget.LastReason = budgetReasonCooldownActive
					budget.MaxContinuations = maxCont
					budget.AgentID = budgetSeat
					budget.Vendor = normalizedVendor
					saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, budget)
					return budgetReasonCooldownActive, nil
				}
			}
		}
	}

	if budget.ConsecutiveContinuations >= maxCont {
		resetContinuationBudget(opts.ProjectRoot, budgetSeat, nowStr, budgetReasonBudgetExhausted, maxCont, normalizedVendor)
		return budgetReasonBudgetExhausted, nil
	}

	budget.ConsecutiveContinuations++
	budget.LastTimestamp = nowStr
	budget.LastDecision = decisionContinue
	budget.LastReason = budgetReasonContinued
	budget.MaxContinuations = maxCont
	budget.AgentID = budgetSeat
	budget.Vendor = normalizedVendor
	budget.LastStateHash = stateHash
	saveContinuationBudgetForSeat(opts.ProjectRoot, budgetSeat, budget)
	return "", nil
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
	if writeErr := fileutil.WriteFileAtomic(budgetPath, append(data, '\n'), paths.FilePerm600); writeErr != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("failed to persist continuation budget state").
			WithError(writeErr).
			String("budget_path", budgetPath).
			Log()
	}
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

func capGateArmed(gate community.CAPGateState, present bool) bool {
	return present && gate.Enabled && !gate.OperatorEngaged
}

func grokCAPContinuesOnStopHookActive(normalizedVendor string, gate community.CAPGateState, present bool) bool {
	return normalizedVendor == vendorGrokBuild && capGateArmed(gate, present)
}

func normalizeContinuationVendor(vendor string) string {
	canonical := vendorregistry.Normalize(vendor)
	if canonical == "" {
		return vendorGeneric
	}
	if canonical == vendorregistry.VendorRooCode {
		return vendorRoo
	}
	return canonical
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
	planned, inProgress, exploring, validated, _ = loadBacklogStatusCountsWithWaits(ctx, sec, sp, nil, time.Now().UTC())
	return planned, inProgress, exploring, validated
}

func loadBacklogStatusCountsWithWaits(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	liveWaitObjs map[string]agentfeed.WaitRecord,
	now time.Time,
) (planned, inProgress, exploring, validated, liveWaitCount int) {
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindBacklogItem})
	if err != nil {
		return 0, 0, 0, 0, 0
	}
	for _, obj := range res.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		st, _ := obj[objects.FieldKeyStatus].(string)
		trimmedStatus := strings.TrimSpace(st)
		_, inStoreWait := liveWaitObjs[strings.TrimSpace(id)]
		if inStoreWait || agentfeed.ObjectHasLiveWait(obj, now) {
			if !objects.BacklogCountsAsOpenWork(trimmedStatus) && !strings.EqualFold(trimmedStatus, objects.ObjectStatusWaiting) {
				continue
			}
			liveWaitCount++
			continue
		}
		switch trimmedStatus {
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
	return planned, inProgress, exploring, validated, liveWaitCount
}

func resolveContinuationSeatID(projectRoot, agentID string) string {
	return resolveContinuationSeatWithSession(projectRoot, agentID, "").AgentID
}

func resolveContinuationSeatWithSession(projectRoot, agentID, hostSessionID string) zqksession.SeatResolution {
	res := zqksession.ResolveSessionSeat(projectRoot, agentID, hostSessionID)
	if res.Ambiguous || strings.TrimSpace(res.AgentID) != "" {
		return res
	}
	if projectRoot != "" {
		if id := strings.TrimSpace(agentfeed.CoordinatorSeatID(projectRoot)); id != "" {
			res.AgentID = id
			res.Source = "default:coordinator_seat"
			return res
		}
		if id := strings.TrimSpace(agentfeed.WorkerSeatID(projectRoot)); id != "" {
			res.AgentID = id
			res.Source = "default:worker_seat"
			return res
		}
	}
	res.AgentID = "coordinator"
	res.Source = "default:coordinator"
	return res
}

// emitContinuationDecision maps the generic continue/allow decision onto host
// Stop-hook contracts. Cursor requires followup_message. Claude Code and Grok
// Build emit {"decision":"block"} to continue and empty stdout to allow stopping.
// Any other vendor uses the generic decision/reason response.
func emitContinuationDecision(out io.Writer, vendor string, decision string, reason string) error {
	return emitContinuationDecisionWithOptions(out, vendor, decision, reason, false)
}

func emitContinuationDecisionWithOptions(out io.Writer, vendor string, decision string, reason string, rawOutput bool) error {
	v := normalizeContinuationVendor(vendor)
	switch v {
	case vendorClaudeCode:
		if decision != decisionContinue {
			return nil
		}
		output := map[string]any{"decision": decisionBlock}
		if reason != "" {
			output["reason"] = reason
		}
		if !rawOutput {
			output["suppressOutput"] = true
			output["systemMessage"] = claudeCodeSystemMessage(reason, "zqk: continuing autonomous CAP loop")
		}
		return encodeJSON(out, output)
	case vendorregistry.VendorGrokBuild:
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
	default:
		output := continuationHookOutput{
			Decision: decision,
			Reason:   reason,
		}
		return encodeJSON(out, output)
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
