// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

// CAP heartbeat outcome constants recorded in .zqk/state/cap_heartbeat_last.json.
const (
	CAPHeartbeatOutcomeDispatched             = "dispatched"
	CAPHeartbeatOutcomeSkippedGateOff         = "skipped_gate_off"
	CAPHeartbeatOutcomeSkippedOperatorEngaged = "skipped_operator_engaged"
	CAPHeartbeatOutcomeSkippedPaused          = "skipped_paused"
	CAPHeartbeatOutcomeSkippedWindow          = "skipped_window"
	CAPHeartbeatOutcomeSkippedBusy            = "skipped_busy"
	CAPHeartbeatOutcomeSkippedBudgetExhausted = "skipped_budget_exhausted"
	CAPHeartbeatOutcomeSkippedDuplicateWake   = "skipped_duplicate_wake"
	CAPHeartbeatOutcomeError                  = "error"
)

const (
	defaultCAPHeartbeatIdleThreshold        = 120 * time.Second
	defaultCAPHeartbeatMaxDispatchesPerHour = 30
	capHeartbeatBudgetWindow                = time.Hour
	capHeartbeatStateDirName                = "state"
	capHeartbeatContinuationBudgetFile      = "continuation_budget.json"
	capHeartbeatContinuationBudgetPrefix    = "continuation_budget_"
	capHeartbeatContinuationBudgetSuffix    = ".json"
	capHeartbeatOperatorActivityFile        = "operator_activity.json"
	capHeartbeatBudgetFileName              = "cap_heartbeat_budget.json"
	capHeartbeatWakeDedupFileName           = "cap_heartbeat_wake_dedup.json"
	capHeartbeatActiveTurnLockFile          = "active_turn.lock"
	capHeartbeatMetadataSkipWindowsKey      = "skip_windows"
	capHeartbeatDefaultNextStep             = "run zqk workflow whats-next"
	capHeartbeatMaxNextStepIDs              = 3

	capHeartbeatLogEventDispatched = "cap_heartbeat_dispatched"
	capHeartbeatLogEventSkipped    = "cap_heartbeat_skipped"
	capHeartbeatLogEventError      = "cap_heartbeat_error"
)

// CapHeartbeatWakeFunc dispatches a CAP heartbeat wake using an explicit binding.
type CapHeartbeatWakeFunc func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error)

// CAPHeartbeatEvidence is the structured audit snapshot persisted atomically to
// .zqk/state/cap_heartbeat_last.json after every cap_heartbeat execution.
type CAPHeartbeatEvidence struct {
	Timestamp         string `json:"timestamp"`
	JobID             string `json:"job_id,omitempty"`
	Outcome           string `json:"outcome"`
	Reason            string `json:"reason,omitempty"`
	Vendor            string `json:"vendor,omitempty"`
	AgentID           string `json:"agent_id,omitempty"`
	DispatchMode      string `json:"dispatch_mode,omitempty"`
	PermissionPosture string `json:"permission_posture,omitempty"`
	DeliveredTo       string `json:"delivered_to,omitempty"`
	PlanID            string `json:"plan_id,omitempty"`
	Stage             string `json:"stage,omitempty"`
	StageAdvancedTo   string `json:"stage_advanced_to,omitempty"`
	StageHoldReason   string `json:"stage_hold_reason,omitempty"`
	NextStep          string `json:"next_step,omitempty"`
	SuppressedCount   int    `json:"suppressed_count,omitempty"`
	UpdatedAt         string `json:"updated_at,omitempty"`
}

type capHeartbeatContinuationBudget struct {
	LastTimestamp string `json:"last_timestamp"`
	AgentID       string `json:"agent_id,omitempty"`
}

type capHeartbeatOperatorActivity struct {
	LastActivityAt string `json:"last_activity_at,omitempty"`
	Timestamp      string `json:"timestamp,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

type capHeartbeatDispatchBudget struct {
	Dispatches []string `json:"dispatches"`
}

// CapHeartbeatHandler executes scheduler-owned CAP heartbeat ticks for the seated
// primary orchestrator. It enforces jobs_paused, skip windows, kernel CAP gate
// state, and seat idleness before dispatching via the abstract primaryorch.Adapter.
type CapHeartbeatHandler struct {
	storage       storagepkg.ObjectStorageProvider
	projectRoot   string
	logger        logging.Logger
	now           func() time.Time
	wakeFn        CapHeartbeatWakeFunc
	idleThreshold time.Duration
}

// NewCapHeartbeatHandler creates a CapHeartbeatHandler with safe defaults.
func NewCapHeartbeatHandler(storage storagepkg.ObjectStorageProvider, projectRoot string, logger logging.Logger) *CapHeartbeatHandler {
	if logger == nil {
		logger = logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	}
	return &CapHeartbeatHandler{
		storage:       storage,
		projectRoot:   projectRoot,
		logger:        logger,
		now:           func() time.Time { return time.Now().UTC() },
		wakeFn:        defaultCapHeartbeatWake,
		idleThreshold: resolveCAPHeartbeatIdleThreshold(defaultCAPHeartbeatIdleThreshold, nil),
	}
}

// Execute runs one CAP heartbeat evaluation and optional wake dispatch.
func (h *CapHeartbeatHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	if h == nil || strings.TrimSpace(h.projectRoot) == emptyValue {
		return errfmt.Errorf("cap_heartbeat: project root required")
	}

	nowFn := h.now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	jobID := CapHeartbeatJobID
	if job != nil && strings.TrimSpace(job.ID) != emptyValue {
		jobID = strings.TrimSpace(job.ID)
	}

	gov, binding, proceed, err := h.evaluateCAPHeartbeatPreGates(now, jobID, job)
	if err != nil || !proceed {
		return err
	}

	// 3b. Evaluate vendor-neutral CAP stage gate in host-driven mode (zero LLM key required)
	// when SCH-cap-orchestrator is not enabled. Runs before busy/budget skips so continuous
	// host-session delivery still advances cap_cycle and appends cap_advance_journal.jsonl.
	currentStage, advancedTo, stageHoldReason := h.evaluateHostDrivenCAPStage(ctx, now, gov)

	return h.dispatchCAPHeartbeatWake(ctx, now, jobID, job, gov, binding, currentStage, advancedTo, stageHoldReason)
}

func (h *CapHeartbeatHandler) evaluateCAPHeartbeatPreGates(
	now time.Time,
	jobID string,
	job *ScheduledJob,
) (*community.CAPGovernor, primaryorch.Binding, bool, error) {
	ts := now.Format(time.RFC3339)

	// 1. Defense-in-depth jobs_paused check.
	if cfg, err := LoadSchedulerConfig(h.projectRoot); err == nil && cfg != nil && cfg.JobsPaused {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp: ts,
			JobID:     jobID,
			Outcome:   CAPHeartbeatOutcomeSkippedPaused,
			Reason:    "scheduler jobs_paused is enabled",
		}, nil)
		return nil, primaryorch.Binding{}, false, nil
	}

	// 2. Skip window check (UTC HH:MM-HH:MM, comma-separated, supports midnight wrap-around).
	if matchedWindow, inWindow := matchCAPHeartbeatSkipWindow(now, resolveCAPHeartbeatSkipWindowsRaw(job)); inWindow {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp: ts,
			JobID:     jobID,
			Outcome:   CAPHeartbeatOutcomeSkippedWindow,
			Reason:    fmt.Sprintf("current UTC time %02d:%02d is within skip window %s", now.Hour(), now.Minute(), matchedWindow),
		}, nil)
		return nil, primaryorch.Binding{}, false, nil
	}

	// 3. Load CAPGateState via community.CAPGovernor.
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: h.projectRoot,
	})
	if err != nil {
		return nil, primaryorch.Binding{}, false, h.recordCAPHeartbeatError(ts, jobID, err)
	}

	gate, present, err := gov.LoadGateState()
	if err != nil {
		return nil, primaryorch.Binding{}, false, h.recordCAPHeartbeatError(ts, jobID, err)
	}

	binding, err := resolveCAPHeartbeatBinding(h.projectRoot, gate)
	if err != nil {
		return nil, primaryorch.Binding{}, false, h.recordCAPHeartbeatError(ts, jobID, err)
	}

	if !present || !gate.Enabled {
		reason := "cap gate is disabled"
		if !present {
			reason = "cap gate state not present"
		}
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:    ts,
			JobID:        jobID,
			Outcome:      CAPHeartbeatOutcomeSkippedGateOff,
			Reason:       reason,
			Vendor:       binding.Adapter,
			AgentID:      binding.AgentID,
			DispatchMode: binding.DispatchMode,
		}, nil)
		return nil, primaryorch.Binding{}, false, nil
	}

	if gate.OperatorEngaged {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:    ts,
			JobID:        jobID,
			Outcome:      CAPHeartbeatOutcomeSkippedOperatorEngaged,
			Reason:       "operator engaged; yielding heartbeat",
			Vendor:       binding.Adapter,
			AgentID:      binding.AgentID,
			DispatchMode: binding.DispatchMode,
		}, nil)
		return nil, primaryorch.Binding{}, false, nil
	}

	return gov, binding, true, nil
}

func (h *CapHeartbeatHandler) recordCAPHeartbeatError(ts, jobID string, err error) error {
	h.recordAndLog(CAPHeartbeatEvidence{
		Timestamp: ts,
		JobID:     jobID,
		Outcome:   CAPHeartbeatOutcomeError,
		Reason:    err.Error(),
	}, err)
	return err
}

func (h *CapHeartbeatHandler) checkCAPHeartbeatDispatchGuards(
	now time.Time,
	jobID string,
	job *ScheduledJob,
	binding primaryorch.Binding,
	currentStage, advancedTo, stageHoldReason string,
) ([]string, bool) {
	ts := now.Format(time.RFC3339)

	// 4. Seat idleness check via active_turn.lock, operator_activity.json, and seat-scoped continuation_budget.
	threshold := resolveCAPHeartbeatIdleThreshold(h.idleThreshold, job)
	if busy, busyReason := h.isSeatRecentlyActive(now, threshold, binding.AgentID); busy {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:       ts,
			JobID:           jobID,
			Outcome:         CAPHeartbeatOutcomeSkippedBusy,
			Reason:          busyReason,
			Vendor:          binding.Adapter,
			AgentID:         binding.AgentID,
			DispatchMode:    binding.DispatchMode,
			Stage:           currentStage,
			StageAdvancedTo: advancedTo,
			StageHoldReason: stageHoldReason,
		}, nil)
		return nil, false
	}

	// 5. Per-root hourly dispatch budget check (.zqk/state/cap_heartbeat_budget.json).
	maxPerHour := resolveCAPHeartbeatMaxDispatchesPerHour(job)
	recentDispatches := h.loadRecentDispatches(now)
	if maxPerHour > 0 && len(recentDispatches) >= maxPerHour {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:       ts,
			JobID:           jobID,
			Outcome:         CAPHeartbeatOutcomeSkippedBudgetExhausted,
			Reason:          fmt.Sprintf("hourly dispatch budget exhausted (%d/%d in last hour)", len(recentDispatches), maxPerHour),
			Vendor:          binding.Adapter,
			AgentID:         binding.AgentID,
			DispatchMode:    binding.DispatchMode,
			Stage:           currentStage,
			StageAdvancedTo: advancedTo,
			StageHoldReason: stageHoldReason,
		}, nil)
		return nil, false
	}
	return recentDispatches, true
}

func (h *CapHeartbeatHandler) dispatchCAPHeartbeatWake(
	ctx context.Context,
	now time.Time,
	jobID string,
	job *ScheduledJob,
	gov *community.CAPGovernor,
	binding primaryorch.Binding,
	currentStage, advancedTo, stageHoldReason string,
) error {
	recentDispatches, ok := h.checkCAPHeartbeatDispatchGuards(now, jobID, job, binding, currentStage, advancedTo, stageHoldReason)
	if !ok {
		return nil
	}

	ts := now.Format(time.RFC3339)

	// 6. Compute next step summary (best-effort; never fails if storage is nil).
	planID, nextStep := h.computeNextStepForStage(ctx, gov, currentStage, stageHoldReason)
	wakeMsg := buildCAPHeartbeatWakeMessageForStage(planID, currentStage, stageHoldReason, nextStep)

	// 6b. Suppress identical unacknowledged CAP heartbeat wakes so the feed is not
	// flooded while stage/hold/plan are unchanged (#3825).
	if suppressed, dedup := h.shouldSuppressDuplicateWake(now, binding.AgentID, currentStage, planID, stageHoldReason, nextStep, wakeMsg); suppressed {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:       ts,
			JobID:           jobID,
			Outcome:         CAPHeartbeatOutcomeSkippedDuplicateWake,
			Reason:          fmt.Sprintf("identical CAP heartbeat wake unacknowledged in feed (suppressed_count=%d, first_seen_at=%s, updated_at=%s)", dedup.SuppressedCount, dedup.FirstSeenAt, dedup.UpdatedAt),
			Vendor:          binding.Adapter,
			AgentID:         binding.AgentID,
			DispatchMode:    binding.DispatchMode,
			PlanID:          planID,
			Stage:           currentStage,
			StageAdvancedTo: advancedTo,
			StageHoldReason: stageHoldReason,
			NextStep:        nextStep,
			SuppressedCount: dedup.SuppressedCount,
			UpdatedAt:       dedup.UpdatedAt,
		}, nil)
		return nil
	}

	// 7. Dispatch wake through the resolved primaryorch.Binding adapter.
	req := primaryorch.WakeRequest{
		TaskID:  jobID,
		Persona: binding.AgentID,
		PlanID:  planID,
		Message: wakeMsg,
	}

	wakeFn := h.wakeFn
	if wakeFn == nil {
		wakeFn = defaultCapHeartbeatWake
	}

	res, err := wakeFn(ctx, h.projectRoot, binding, req)
	if err != nil {
		h.recordAndLog(CAPHeartbeatEvidence{
			Timestamp:       ts,
			JobID:           jobID,
			Outcome:         CAPHeartbeatOutcomeError,
			Reason:          err.Error(),
			Vendor:          binding.Adapter,
			AgentID:         binding.AgentID,
			DispatchMode:    binding.DispatchMode,
			PlanID:          planID,
			Stage:           currentStage,
			StageAdvancedTo: advancedTo,
			StageHoldReason: stageHoldReason,
			NextStep:        nextStep,
		}, err)
		return err
	}

	// 8. Persist rolling dispatch budget window, dedup baseline, and record dispatched evidence.
	h.recordDispatchTimestamp(recentDispatches, now)
	h.recordWakeDispatched(now, binding.AgentID, currentStage, planID, stageHoldReason, nextStep, wakeMsg)

	dispatchReason := emptyValue
	if stageHoldReason != emptyValue {
		dispatchReason = "stage held: " + stageHoldReason
	}
	h.recordAndLog(CAPHeartbeatEvidence{
		Timestamp:         ts,
		JobID:             jobID,
		Outcome:           CAPHeartbeatOutcomeDispatched,
		Reason:            dispatchReason,
		Vendor:            binding.Adapter,
		AgentID:           binding.AgentID,
		DispatchMode:      binding.DispatchMode,
		PermissionPosture: res.PermissionPosture,
		DeliveredTo:       res.DeliveredTo,
		PlanID:            planID,
		Stage:             currentStage,
		StageAdvancedTo:   advancedTo,
		StageHoldReason:   stageHoldReason,
		NextStep:          nextStep,
	}, nil)
	return nil
}

// evaluateHostDrivenCAPStage performs vendor-neutral CAP stage-gate evaluation when
// SCH-cap-orchestrator is not active. It requires no LLM credentials: it inspects
// kernel storage delivery evidence and advances cap_cycle + cap_advance_journal.jsonl
// when the active stage's delivery gate is satisfied.
func (h *CapHeartbeatHandler) evaluateHostDrivenCAPStage(
	ctx context.Context,
	now time.Time,
	gov *community.CAPGovernor,
) (currentStage, advancedTo, holdReason string) {
	if h == nil || h.storage == nil {
		return emptyValue, emptyValue, emptyValue
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	if orchJob := InspectCapOrchestratorJob(ctx, secCtx, h.storage); orchJob.Present && orchJob.Enabled {
		return whatsnext.PeekCAPStage(h.projectRoot), emptyValue, emptyValue
	}

	logger := h.logger
	if logger == nil {
		logger = logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	}

	if whatsnext.CapCycleTamperDetected(h.projectRoot) {
		restored, ok := whatsnext.RestoreCAPStageFromJournal(h.projectRoot)
		logger.Warn("cap_cycle_tamper_detected",
			logging.String("restored", restored),
			logging.Bool("ok", ok))
		return whatsnext.PeekCAPStage(h.projectRoot), emptyValue, "cap_cycle tamper detected; restored from journal"
	}

	counts := h.countBacklogByStatus(ctx, secCtx)
	stage := whatsnext.SelectCAPInstruction(h.projectRoot, counts)
	if !strings.HasPrefix(stage, "cap_stage_") {
		return stage, emptyValue, emptyValue
	}

	var planID string
	if gov != nil {
		if status, err := gov.Inspect(ctx, secCtx, h.storage); err == nil && status != nil {
			planID = strings.TrimSpace(status.ActivePlanID)
		}
	}

	orch := &CapOrchestratorHandler{
		storage:     h.storage,
		projectRoot: h.projectRoot,
		logger:      logger,
	}
	orch.markStageEntered(stage, planID)

	if pending, err := orch.readPendingStage(); err == nil && orch.capStageQuarantineActive(pending) {
		reason := fmt.Sprintf("stage quarantined after %d failure attempts", pending.FailureAttempts)
		logger.Info("cap_heartbeat_stage_quarantine_hold",
			logging.StageField(stage),
			logging.PlanIDField(planID),
			logging.Int("failure_attempts", pending.FailureAttempts))
		return stage, emptyValue, reason
	}

	_, cvsID, focus := orch.readPendingAndResolveBoundCVS(ctx)
	ok, detail := orch.stageDeliveryComplete(ctx, stage)
	if !ok {
		logger.Info("cap_heartbeat_stage_held",
			logging.StageField(stage),
			logging.String("reason", detail))
		return stage, emptyValue, detail
	}

	arts := orch.readReceiptArtifactIDs()
	next := whatsnext.AdvanceCAPStageWithSource(h.projectRoot, stage, cvsID, focus, arts, CAPStageDriverHeartbeat)
	orch.clearCAPStageQuarantine()
	orch.writeStateFile(CapStagePendingFile, CapStagePending{
		Stage:           next,
		EnteredAt:       now.UTC().Format(time.RFC3339),
		PlanID:          planID,
		CvsID:           cvsID,
		FocusChildCvsID: focus,
		Attempts:        0,
		LastAttemptAt:   now.UTC().Format(time.RFC3339),
	})
	logger.Info("cap_heartbeat_stage_advanced",
		logging.String("completed", stage),
		logging.String("next", next),
		logging.String("cvs_id", cvsID),
		logging.String("source", CAPStageDriverHeartbeat))
	return next, next, emptyValue
}

func (h *CapHeartbeatHandler) countBacklogByStatus(ctx context.Context, secCtx *pkgctx.SecurityContext) map[string]int {
	counts := make(map[string]int)
	if h == nil || h.storage == nil {
		return counts
	}
	res, err := h.storage.List(ctx, secCtx, pkgctx.GetStorageContext(), storagepkg.ListFilter{
		Kind:   objects.KindBacklogItem,
		Fields: []string{objects.FieldKeyStatus},
	})
	if err != nil || res == nil {
		return counts
	}
	for _, obj := range res.Objects {
		st, _ := obj[objects.FieldKeyStatus].(string)
		if normalized := strings.ToLower(strings.TrimSpace(st)); normalized != emptyValue {
			counts[normalized]++
		}
	}
	return counts
}

func resolveCAPHeartbeatBinding(projectRoot string, gate community.CAPGateState) (primaryorch.Binding, error) {
	binding, err := primaryorch.LoadBinding(projectRoot)
	if err != nil {
		return primaryorch.Binding{}, err
	}
	if v := strings.TrimSpace(gate.Vendor); v != emptyValue {
		binding.Adapter = v
	}
	if id := strings.TrimSpace(gate.AgentID); id != emptyValue {
		binding.AgentID = id
	}
	if sid := strings.TrimSpace(gate.SessionID); sid != emptyValue {
		binding.SessionID = sid
	}
	if dm := strings.TrimSpace(gate.DispatchMode); dm != emptyValue {
		binding.DispatchMode = dm
	}
	if pm := strings.TrimSpace(gate.PermissionMode); pm != emptyValue {
		binding.PermissionMode = pm
	}
	if len(gate.AllowedTools) > 0 {
		var tools []string
		for _, t := range gate.AllowedTools {
			if trimmed := strings.TrimSpace(t); trimmed != emptyValue {
				tools = append(tools, trimmed)
			}
		}
		if len(tools) > 0 {
			binding.AllowedTools = tools
		}
	}
	return binding, nil
}

func defaultCapHeartbeatWake(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
	ad, err := primaryorch.ResolveAdapter(b)
	if err != nil {
		return primaryorch.WakeResult{}, err
	}
	if strings.TrimSpace(req.Message) == emptyValue {
		req.Message = primaryorch.ComposeWakeMessage(req)
	}
	return ad.Wake(ctx, projectRoot, b, req)
}

func (h *CapHeartbeatHandler) isSeatRecentlyActive(now time.Time, threshold time.Duration, agentID string) (bool, string) {
	// 1. Active turn lock (.zqk/agent-runtime/active_turn.lock) indicates an in-flight turn.
	lockPath := paths.AgentRuntimeFile(h.projectRoot, capHeartbeatActiveTurnLockFile)
	if fileutil.IsRegularFile(lockPath) {
		return true, "active turn lock present (.zqk/agent-runtime/active_turn.lock)"
	}

	if threshold <= 0 {
		return false, emptyValue
	}

	// 2. Recent interactive operator activity (.zqk/state/operator_activity.json).
	opPath := filepath.Join(h.projectRoot, paths.ProjectDataDir, capHeartbeatStateDirName, capHeartbeatOperatorActivityFile)
	if data, err := fileutil.ReadFile(opPath); err == nil {
		var act capHeartbeatOperatorActivity
		if err := json.Unmarshal(data, &act); err == nil {
			if ts, ok := parseFirstRFC3339(act.LastActivityAt, act.Timestamp, act.UpdatedAt); ok {
				elapsed := now.Sub(ts.UTC())
				if elapsed >= 0 && elapsed < threshold {
					return true, fmt.Sprintf("recent operator activity %s ago (< idle threshold %s)", elapsed.Round(time.Second), threshold)
				}
			}
		}
	}

	// 3. Recent continuation hook activity — prefer seat-scoped continuation_budget_<seat>.json
	// so peer host hooks never mask an idle orchestrator seat with false skipped_busy (GH-3025).
	budget, ok := h.loadSeatContinuationBudget(agentID)
	if !ok {
		return false, emptyValue
	}
	lastTS, ok := parseFirstRFC3339(budget.LastTimestamp)
	if !ok {
		return false, emptyValue
	}
	elapsed := now.Sub(lastTS.UTC())
	if elapsed >= 0 && elapsed < threshold {
		return true, fmt.Sprintf("recent continuation %s ago (< idle threshold %s)", elapsed.Round(time.Second), threshold)
	}
	return false, emptyValue
}

func sanitizeCAPHeartbeatSeatToken(seatID string) string {
	trimmed := strings.TrimSpace(seatID)
	if trimmed == emptyValue {
		return emptyValue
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
	return strings.Trim(b.String(), "_")
}

func (h *CapHeartbeatHandler) loadSeatContinuationBudget(agentID string) (capHeartbeatContinuationBudget, bool) {
	stateDir := filepath.Join(h.projectRoot, paths.ProjectDataDir, capHeartbeatStateDirName)
	trimmedSeat := strings.TrimSpace(agentID)
	if token := sanitizeCAPHeartbeatSeatToken(trimmedSeat); token != emptyValue {
		seatPath := filepath.Join(stateDir, capHeartbeatContinuationBudgetPrefix+token+capHeartbeatContinuationBudgetSuffix)
		if data, err := fileutil.ReadFile(seatPath); err == nil {
			var budget capHeartbeatContinuationBudget
			if err := json.Unmarshal(data, &budget); err == nil {
				return budget, true
			}
			return capHeartbeatContinuationBudget{}, false
		}
	}

	// Backward-compatible fallback to global continuation_budget.json only when unscoped
	// or explicitly owned by the target seat (ignore foreign seats' writes).
	legacyPath := filepath.Join(stateDir, capHeartbeatContinuationBudgetFile)
	data, err := fileutil.ReadFile(legacyPath)
	if err != nil {
		return capHeartbeatContinuationBudget{}, false
	}
	var budget capHeartbeatContinuationBudget
	if err := json.Unmarshal(data, &budget); err != nil {
		return capHeartbeatContinuationBudget{}, false
	}
	if trimmedSeat != emptyValue && strings.TrimSpace(budget.AgentID) != emptyValue && !strings.EqualFold(strings.TrimSpace(budget.AgentID), trimmedSeat) {
		return capHeartbeatContinuationBudget{}, false
	}
	return budget, true
}

func parseFirstRFC3339(candidates ...string) (time.Time, bool) {
	for _, raw := range candidates {
		trimmed := strings.TrimSpace(raw)
		if trimmed == emptyValue {
			continue
		}
		if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func (h *CapHeartbeatHandler) dispatchBudgetPath() string {
	return filepath.Join(h.projectRoot, paths.ProjectDataDir, capHeartbeatStateDirName, capHeartbeatBudgetFileName)
}

func (h *CapHeartbeatHandler) loadRecentDispatches(now time.Time) []string {
	data, err := fileutil.ReadFile(h.dispatchBudgetPath())
	if err != nil {
		return nil
	}
	var doc capHeartbeatDispatchBudget
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	var recent []string
	for _, raw := range doc.Dispatches {
		ts, ok := parseFirstRFC3339(raw)
		if !ok {
			continue
		}
		elapsed := now.Sub(ts.UTC())
		if elapsed >= 0 && elapsed < capHeartbeatBudgetWindow {
			recent = append(recent, ts.UTC().Format(time.RFC3339))
		}
	}
	return recent
}

func (h *CapHeartbeatHandler) recordDispatchTimestamp(recent []string, now time.Time) {
	updated := make([]string, 0, len(recent))
	updated = append(updated, recent...)
	updated = append(updated, now.UTC().Format(time.RFC3339))
	data, err := json.MarshalIndent(capHeartbeatDispatchBudget{Dispatches: updated}, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	if err := fileutil.WriteDurableStandardFile(h.dispatchBudgetPath(), data); err != nil && h.logger != nil {
		h.logger.Warn("cap_heartbeat_budget_persist_failed",
			logging.String("path", h.dispatchBudgetPath()),
			logging.ErrorTextField(err.Error()),
		)
	}
}

func resolveCAPHeartbeatMaxDispatchesPerHour(job *ScheduledJob) int {
	if job != nil && job.EnvironmentVariables != nil {
		if raw, ok := job.EnvironmentVariables[EnvKeyCAPHeartbeatMaxDispatchesPerHour]; ok {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
				return n
			}
		}
	}
	if raw := os.Getenv(EnvKeyCAPHeartbeatMaxDispatchesPerHour); strings.TrimSpace(raw) != emptyValue {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			return n
		}
	}
	return defaultCAPHeartbeatMaxDispatchesPerHour
}

func (h *CapHeartbeatHandler) computeNextStepForStage(
	ctx context.Context,
	gov *community.CAPGovernor,
	stage string,
	holdReason string,
) (planID, nextStep string) {
	planID, baseNext := h.computeNextStep(ctx, gov)
	switch stage {
	case "cap_stage_review":
		if planID != emptyValue {
			return planID, fmt.Sprintf("review & verify plan %s (produce .zqk/state/cap_review_result.json or verified .zqk/state/cap_stage_receipt.json)", planID)
		}
		return planID, "review & verify cycle deliverables (produce .zqk/state/cap_review_result.json or verified .zqk/state/cap_stage_receipt.json)"
	case "cap_stage_metrics":
		return planID, "capture cycle metrics (produce .zqk/state/cap_metrics_latest.json or verified .zqk/state/cap_stage_receipt.json)"
	case "cap_stage_self_improvement":
		return planID, "run self-improvement audit (produce .zqk/state/cap_self_improvement_result.json or verified .zqk/state/cap_stage_receipt.json)"
	case "cap_stage_sentinel":
		return planID, "run sentinel inspection (produce .zqk/state/cap_sentinel_directive.txt or verified .zqk/state/cap_stage_receipt.json)"
	default:
		_ = holdReason
		return planID, baseNext
	}
}

func (h *CapHeartbeatHandler) computeNextStep(ctx context.Context, gov *community.CAPGovernor) (planID, nextStep string) {
	var planTitle string
	if gov != nil {
		if status, err := gov.Inspect(ctx, pkgctx.NewSystemSecurityContext(), h.storage); err == nil && status != nil {
			planID = strings.TrimSpace(status.ActivePlanID)
			planTitle = strings.TrimSpace(status.ActivePlanTitle)
		}
	}

	var shovelReadyBLIs, activeTasks []string
	if planID != emptyValue {
		shovelReadyBLIs, activeTasks = h.inspectPlanActionableWork(ctx, planID)
	}

	amb := whatsnext.LoadKernelAmbience(h.projectRoot)
	fill := whatsnext.CompileFillItem(&amb)

	switch {
	case planID != emptyValue && len(shovelReadyBLIs) > 0 && len(activeTasks) > 0:
		nextStep = fmt.Sprintf(
			"claim/orchestrate plan %s (%d shovel-ready BLIs: %s; %d active tasks: %s)",
			planID,
			len(shovelReadyBLIs),
			formatCAPNextStepIDs(shovelReadyBLIs, capHeartbeatMaxNextStepIDs),
			len(activeTasks),
			formatCAPNextStepIDs(activeTasks, capHeartbeatMaxNextStepIDs),
		)
	case planID != emptyValue && len(shovelReadyBLIs) > 0:
		nextStep = fmt.Sprintf(
			"claim/orchestrate plan %s (%d shovel-ready BLIs: %s)",
			planID,
			len(shovelReadyBLIs),
			formatCAPNextStepIDs(shovelReadyBLIs, capHeartbeatMaxNextStepIDs),
		)
	case planID != emptyValue && len(activeTasks) > 0:
		nextStep = fmt.Sprintf(
			"continue plan %s (%d active agent tasks: %s)",
			planID,
			len(activeTasks),
			formatCAPNextStepIDs(activeTasks, capHeartbeatMaxNextStepIDs),
		)
	case planID != emptyValue && fill != nil && strings.TrimSpace(fill.CommandHint) != emptyValue:
		nextStep = fmt.Sprintf("continue plan %s (fill: %s)", planID, strings.TrimSpace(fill.CommandHint))
	case planID != emptyValue && planTitle != emptyValue:
		nextStep = fmt.Sprintf("continue plan %s (%s)", planID, planTitle)
	case planID != emptyValue:
		nextStep = fmt.Sprintf("continue active plan %s", planID)
	case fill != nil && strings.TrimSpace(fill.CommandHint) != emptyValue:
		if strings.TrimSpace(fill.Reason) != emptyValue {
			nextStep = fmt.Sprintf("%s: %s", strings.TrimSpace(fill.Reason), strings.TrimSpace(fill.CommandHint))
		} else {
			nextStep = strings.TrimSpace(fill.CommandHint)
		}
	default:
		nextStep = capHeartbeatDefaultNextStep
	}
	return planID, nextStep
}

// inspectPlanActionableWork discovers shovel-ready backlog_items and in-flight
// agent_tasks belonging to planID so CAP heartbeat wakes prioritize active plan
// delivery over draft-plane housekeeping.
func (h *CapHeartbeatHandler) inspectPlanActionableWork(ctx context.Context, planID string) (shovelReadyBLIs, activeTasks []string) {
	if h == nil || h.storage == nil {
		return nil, nil
	}
	normPlanID := normalizeCAPRefID(planID)
	if normPlanID == emptyValue {
		return nil, nil
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	storCtx := pkgctx.GetStorageContext()

	planBLISet := make(map[string]struct{})
	if planObj, err := h.storage.Read(ctx, secCtx, normPlanID); err == nil && planObj != nil {
		for _, ref := range extractCAPRefList(planObj[objects.FieldKeyBacklogItemRefs]) {
			if id := normalizeCAPRefID(ref); id != emptyValue {
				planBLISet[id] = struct{}{}
			}
		}
	}

	if res, err := h.storage.List(ctx, secCtx, storCtx, storagepkg.ListFilter{
		Kind: objects.KindBacklogItem,
	}); err == nil && res != nil {
		for _, obj := range res.Objects {
			bliID, _ := obj[objects.FieldKeyID].(string)
			bliID = strings.TrimSpace(bliID)
			if bliID == emptyValue {
				continue
			}
			if !capObjectBelongsToPlan(obj, bliID, normPlanID, planBLISet) {
				continue
			}
			planBLISet[bliID] = struct{}{}
			status, _ := obj[objects.FieldKeyStatus].(string)
			if isCAPShovelReadyBLIStatus(status) {
				shovelReadyBLIs = append(shovelReadyBLIs, bliID)
			}
		}
	}

	if res, err := h.storage.List(ctx, secCtx, storCtx, storagepkg.ListFilter{
		Kind: objects.KindAgentTask,
	}); err == nil && res != nil {
		for _, obj := range res.Objects {
			taskID, _ := obj[objects.FieldKeyID].(string)
			taskID = strings.TrimSpace(taskID)
			if taskID == emptyValue {
				continue
			}
			status, _ := obj[objects.FieldKeyStatus].(string)
			if !isCAPActiveAgentTaskStatus(status) {
				continue
			}
			if capTaskBelongsToPlan(obj, normPlanID, planBLISet) {
				activeTasks = append(activeTasks, taskID)
			}
		}
	}

	sort.Strings(shovelReadyBLIs)
	sort.Strings(activeTasks)
	return shovelReadyBLIs, activeTasks
}

func capObjectBelongsToPlan(obj map[string]any, objID, planID string, planBLISet map[string]struct{}) bool {
	if _, ok := planBLISet[objID]; ok {
		return true
	}
	if raw := objects.GetString(obj, objects.FieldKeyPriorityPlanRef); raw != emptyValue && normalizeCAPRefID(raw) == planID {
		return true
	}
	for _, ref := range extractCAPRefList(obj[objects.FieldKeyPriorityPlanRefs]) {
		if normalizeCAPRefID(ref) == planID {
			return true
		}
	}
	return false
}

func capTaskBelongsToPlan(obj map[string]any, planID string, planBLISet map[string]struct{}) bool {
	if raw := objects.GetString(obj, objects.FieldKeyPriorityPlanRef); raw != emptyValue && normalizeCAPRefID(raw) == planID {
		return true
	}
	if raw := objects.GetString(obj, objects.FieldKeyBacklogItemRef); raw != emptyValue {
		if _, matched := planBLISet[normalizeCAPRefID(raw)]; matched {
			return true
		}
	}
	return false
}

func normalizeCAPRefID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed
}

func extractCAPRefList(val any) []string {
	switch typed := val.(type) {
	case []string:
		return typed
	case []any:
		var out []string
		for _, item := range typed {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func isCAPShovelReadyBLIStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case emptyValue,
		objects.ObjectStatusPlanned,
		objects.ObjectStatusOpen,
		objects.ObjectStatusNotStarted,
		objects.ObjectStatusApproved,
		objects.ObjectStatusPending,
		objects.ObjectStatusPendingImplementation,
		objects.ObjectStatusInProgress,
		objects.ObjectStatusActive,
		objects.ObjectStatusPendingVerification,
		objects.ObjectStatusAwaitingVerification:
		return true
	default:
		return false
	}
}

func isCAPActiveAgentTaskStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusInProgress,
		objects.ObjectStatusActive,
		objects.ObjectStatusPending,
		objects.ObjectStatusProcessing,
		objects.ObjectStatusPendingImplementation,
		objects.ObjectStatusPendingVerification,
		objects.ObjectStatusAwaitingVerification:
		return true
	default:
		return false
	}
}

func formatCAPNextStepIDs(ids []string, limit int) string {
	if len(ids) == 0 {
		return emptyValue
	}
	if limit <= 0 || len(ids) <= limit {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(ids[:limit], ", "), len(ids)-limit)
}

func buildCAPHeartbeatWakeMessageForStage(planID, stage, holdReason, nextStep string) string {
	var parts []string
	parts = append(parts, "CAP heartbeat wake:")
	if strings.TrimSpace(stage) != emptyValue {
		parts = append(parts, "stage="+strings.TrimSpace(stage))
	}
	if strings.TrimSpace(planID) != emptyValue {
		parts = append(parts, "plan="+strings.TrimSpace(planID))
	}
	if strings.TrimSpace(nextStep) != emptyValue {
		parts = append(parts, "next="+strings.TrimSpace(nextStep))
	}
	if strings.TrimSpace(holdReason) != emptyValue {
		parts = append(parts, "hold="+strings.TrimSpace(holdReason))
	}
	return strings.Join(parts, " ")
}

func (h *CapHeartbeatHandler) evidencePath() string {
	return filepath.Join(h.projectRoot, paths.ProjectDataDir, capHeartbeatStateDirName, community.CAPHeartbeatLastFileName)
}

type capHeartbeatWakeDedupState struct {
	AgentID          string `json:"agent_id"`
	Stage            string `json:"stage,omitempty"`
	PlanID           string `json:"plan_id,omitempty"`
	StageHoldReason  string `json:"stage_hold_reason,omitempty"`
	NextStep         string `json:"next_step,omitempty"`
	Message          string `json:"message"`
	FirstSeenAt      string `json:"first_seen_at"`
	UpdatedAt        string `json:"updated_at"`
	LastDispatchedAt string `json:"last_dispatched_at"`
	SuppressedCount  int    `json:"suppressed_count"`
}

func (h *CapHeartbeatHandler) wakeDedupPath() string {
	return filepath.Join(h.projectRoot, paths.ProjectDataDir, capHeartbeatStateDirName, capHeartbeatWakeDedupFileName)
}

func (h *CapHeartbeatHandler) loadWakeDedupState() (capHeartbeatWakeDedupState, bool) {
	data, err := fileutil.ReadFile(h.wakeDedupPath())
	if err != nil {
		return capHeartbeatWakeDedupState{}, false
	}
	var st capHeartbeatWakeDedupState
	if err := json.Unmarshal(data, &st); err != nil {
		return capHeartbeatWakeDedupState{}, false
	}
	return st, true
}

func (h *CapHeartbeatHandler) persistWakeDedupState(st capHeartbeatWakeDedupState) {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	if err := fileutil.WriteDurableStandardFile(h.wakeDedupPath(), data); err != nil && h.logger != nil {
		h.logger.Warn("cap_heartbeat_dedup_persist_failed",
			logging.String("path", h.wakeDedupPath()),
			logging.ErrorTextField(err.Error()),
		)
	}
}

func (h *CapHeartbeatHandler) hasUnackedIdenticalCAPWake(agentID, wakeMsg string) bool {
	target := strings.TrimSpace(wakeMsg)
	if target == emptyValue || strings.TrimSpace(h.projectRoot) == emptyValue {
		return false
	}
	items, err := agentfeed.ListInboxUnacked(h.projectRoot, agentfeed.Seat{AgentID: strings.TrimSpace(agentID)}, 0)
	if err != nil {
		return false
	}
	for _, item := range items {
		if strings.TrimSpace(item.Message) == target {
			return true
		}
	}
	return false
}

func (h *CapHeartbeatHandler) shouldSuppressDuplicateWake(
	now time.Time,
	agentID, stage, planID, holdReason, nextStep, wakeMsg string,
) (bool, capHeartbeatWakeDedupState) {
	if !h.hasUnackedIdenticalCAPWake(agentID, wakeMsg) {
		return false, capHeartbeatWakeDedupState{}
	}
	ts := now.UTC().Format(time.RFC3339)
	st, ok := h.loadWakeDedupState()
	if !ok || strings.TrimSpace(st.AgentID) != strings.TrimSpace(agentID) || strings.TrimSpace(st.Message) != strings.TrimSpace(wakeMsg) {
		st = capHeartbeatWakeDedupState{
			AgentID:          strings.TrimSpace(agentID),
			Stage:            strings.TrimSpace(stage),
			PlanID:           strings.TrimSpace(planID),
			StageHoldReason:  strings.TrimSpace(holdReason),
			NextStep:         strings.TrimSpace(nextStep),
			Message:          strings.TrimSpace(wakeMsg),
			FirstSeenAt:      ts,
			UpdatedAt:        ts,
			LastDispatchedAt: ts,
			SuppressedCount:  1,
		}
	} else {
		st.SuppressedCount++
		st.UpdatedAt = ts
	}
	h.persistWakeDedupState(st)
	return true, st
}

func (h *CapHeartbeatHandler) recordWakeDispatched(now time.Time, agentID, stage, planID, holdReason, nextStep, wakeMsg string) {
	ts := now.UTC().Format(time.RFC3339)
	h.persistWakeDedupState(capHeartbeatWakeDedupState{
		AgentID:          strings.TrimSpace(agentID),
		Stage:            strings.TrimSpace(stage),
		PlanID:           strings.TrimSpace(planID),
		StageHoldReason:  strings.TrimSpace(holdReason),
		NextStep:         strings.TrimSpace(nextStep),
		Message:          strings.TrimSpace(wakeMsg),
		FirstSeenAt:      ts,
		UpdatedAt:        ts,
		LastDispatchedAt: ts,
		SuppressedCount:  0,
	})
}

func (h *CapHeartbeatHandler) persistEvidence(ev CAPHeartbeatEvidence) error {
	data, err := json.MarshalIndent(ev, "", "  ")
	if err != nil {
		return errfmt.Newf("cap_heartbeat: marshal evidence").Wrap(err)
	}
	data = append(data, '\n')
	return fileutil.WriteDurableStandardFile(h.evidencePath(), data)
}

func (h *CapHeartbeatHandler) recordAndLog(ev CAPHeartbeatEvidence, wakeErr error) {
	if err := h.persistEvidence(ev); err != nil && h.logger != nil {
		h.logger.Warn("cap_heartbeat_evidence_persist_failed",
			logging.String("path", h.evidencePath()),
			logging.ErrorTextField(err.Error()),
		)
	}
	if h.logger == nil {
		return
	}
	fields := []logging.Field{
		logging.String("job_id", ev.JobID),
		logging.String("outcome", ev.Outcome),
	}
	if ev.Reason != emptyValue {
		fields = append(fields, logging.String("reason", ev.Reason))
	}
	if ev.Vendor != emptyValue {
		fields = append(fields, logging.String("vendor", ev.Vendor))
	}
	if ev.AgentID != emptyValue {
		fields = append(fields, logging.String("agent_id", ev.AgentID))
	}
	if ev.DispatchMode != emptyValue {
		fields = append(fields, logging.String("dispatch_mode", ev.DispatchMode))
	}
	if ev.PermissionPosture != emptyValue {
		fields = append(fields, logging.String("permission_posture", ev.PermissionPosture))
	}
	if ev.DeliveredTo != emptyValue {
		fields = append(fields, logging.String("delivered_to", ev.DeliveredTo))
	}
	if ev.PlanID != emptyValue {
		fields = append(fields, logging.PlanIDField(ev.PlanID))
	}
	if ev.Stage != emptyValue {
		fields = append(fields, logging.StageField(ev.Stage))
	}
	if ev.StageAdvancedTo != emptyValue {
		fields = append(fields, logging.String("stage_advanced_to", ev.StageAdvancedTo))
	}
	if ev.StageHoldReason != emptyValue {
		fields = append(fields, logging.String("stage_hold_reason", ev.StageHoldReason))
	}

	switch ev.Outcome {
	case CAPHeartbeatOutcomeDispatched:
		h.logger.Info(capHeartbeatLogEventDispatched, fields...)
	case CAPHeartbeatOutcomeError:
		h.logger.Error(capHeartbeatLogEventError, wakeErr, fields...)
	default:
		h.logger.Info(capHeartbeatLogEventSkipped, fields...)
	}
}

func resolveCAPHeartbeatIdleThreshold(base time.Duration, job *ScheduledJob) time.Duration {
	if base <= 0 {
		base = defaultCAPHeartbeatIdleThreshold
	}
	if job != nil && job.EnvironmentVariables != nil {
		if raw, ok := job.EnvironmentVariables[EnvKeyCAPHeartbeatIdleSeconds]; ok {
			if d, valid := parsePositiveSeconds(raw); valid {
				return d
			}
		}
	}
	if raw := os.Getenv(EnvKeyCAPHeartbeatIdleSeconds); strings.TrimSpace(raw) != emptyValue {
		if d, valid := parsePositiveSeconds(raw); valid {
			return d
		}
	}
	return base
}

func parsePositiveSeconds(raw string) (time.Duration, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

func resolveCAPHeartbeatSkipWindowsRaw(job *ScheduledJob) string {
	if job == nil {
		return emptyValue
	}
	if job.EnvironmentVariables != nil {
		if raw := strings.TrimSpace(job.EnvironmentVariables[EnvKeyCAPHeartbeatSkipWindows]); raw != emptyValue {
			return raw
		}
	}
	if job.Metadata != nil {
		if raw, ok := job.Metadata[capHeartbeatMetadataSkipWindowsKey].(string); ok {
			return strings.TrimSpace(raw)
		}
	}
	return emptyValue
}

func matchCAPHeartbeatSkipWindow(nowUTC time.Time, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == emptyValue {
		return emptyValue, false
	}
	curMinutes := nowUTC.UTC().Hour()*60 + nowUTC.UTC().Minute()
	for _, seg := range strings.Split(raw, ",") {
		win := strings.TrimSpace(seg)
		if win == emptyValue {
			continue
		}
		startMin, endMin, ok := parseUTCSkipWindow(win)
		if !ok || startMin == endMin {
			continue
		}
		if startMin < endMin {
			if curMinutes >= startMin && curMinutes < endMin {
				return win, true
			}
		} else {
			// Midnight wrap-around window (e.g. 22:00-06:00).
			if curMinutes >= startMin || curMinutes < endMin {
				return win, true
			}
		}
	}
	return emptyValue, false
}

func parseUTCSkipWindow(win string) (startMin, endMin int, ok bool) {
	parts := strings.Split(win, "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	s, ok1 := parseHHMMMinutes(parts[0])
	e, ok2 := parseHHMMMinutes(parts[1])
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return s, e, true
}

func parseHHMMMinutes(raw string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}
