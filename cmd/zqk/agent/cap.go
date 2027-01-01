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

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const (
	capFlagVendor          = "vendor"
	capFlagAgentID         = "agent-id"
	capFlagSessionID       = "session-id"
	capFlagDispatchMode    = "dispatch-mode"
	capFlagPermissionMode  = "permission-mode"
	capFlagAllowedTools    = "allowed-tools"
	capFlagBy              = "by"
	capFlagReason          = "reason"
	capFlagOperatorEngaged = "operator-engaged"
	capFlagFormat          = "format"
	capFlagStrict          = "strict"

	capFormatText  = "text"
	capFormatTable = "table"
	capFormatJSON  = "json"
	capFormatYAML  = "yaml"
)

// capStatusPayload is the structured response for `zqk agent cap status`.
type capStatusPayload struct {
	Enabled                bool                              `json:"enabled" yaml:"enabled"`
	OperatorEngaged        bool                              `json:"operator_engaged" yaml:"operator_engaged"`
	Vendor                 string                            `json:"vendor,omitempty" yaml:"vendor,omitempty"`
	AgentID                string                            `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	SessionID              string                            `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	DispatchMode           string                            `json:"dispatch_mode,omitempty" yaml:"dispatch_mode,omitempty"`
	PermissionMode         string                            `json:"permission_mode,omitempty" yaml:"permission_mode,omitempty"`
	AllowedTools           []string                          `json:"allowed_tools,omitempty" yaml:"allowed_tools,omitempty"`
	StartedBy              string                            `json:"started_by,omitempty" yaml:"started_by,omitempty"`
	StoppedBy              string                            `json:"stopped_by,omitempty" yaml:"stopped_by,omitempty"`
	Reason                 string                            `json:"reason,omitempty" yaml:"reason,omitempty"`
	UpdatedAt              string                            `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
	MarkerPresent          bool                              `json:"marker_present" yaml:"marker_present"`
	ActivePlanID           string                            `json:"active_plan_id,omitempty" yaml:"active_plan_id,omitempty"`
	Stage                  string                            `json:"stage,omitempty" yaml:"stage,omitempty"`
	StageDriver            string                            `json:"stage_driver" yaml:"stage_driver"`
	StageHoldReason        string                            `json:"stage_hold_reason,omitempty" yaml:"stage_hold_reason,omitempty"`
	StageHoldRemediation   string                            `json:"stage_hold_remediation,omitempty" yaml:"stage_hold_remediation,omitempty"`
	StageNote              string                            `json:"stage_note,omitempty" yaml:"stage_note,omitempty"`
	Attempts               int                               `json:"attempts" yaml:"attempts"`
	Quarantined            bool                              `json:"quarantined" yaml:"quarantined"`
	LastAdvance            *whatsnext.CapAdvanceJournalEntry `json:"last_advance,omitempty" yaml:"last_advance,omitempty"`
	HeartbeatJobID         string                            `json:"heartbeat_job_id,omitempty" yaml:"heartbeat_job_id,omitempty"`
	HeartbeatJobEnabled    bool                              `json:"heartbeat_job_enabled" yaml:"heartbeat_job_enabled"`
	HeartbeatJobSchedule   string                            `json:"heartbeat_job_schedule,omitempty" yaml:"heartbeat_job_schedule,omitempty"`
	OrchestratorJobID      string                            `json:"orchestrator_job_id,omitempty" yaml:"orchestrator_job_id,omitempty"`
	OrchestratorJobEnabled bool                              `json:"orchestrator_job_enabled,omitempty" yaml:"orchestrator_job_enabled,omitempty"`
	LastHeartbeat          any                               `json:"last_heartbeat,omitempty" yaml:"last_heartbeat,omitempty"`
	SchedulerRunning       bool                              `json:"scheduler_running" yaml:"scheduler_running"`
	HeartbeatStale         bool                              `json:"heartbeat_stale,omitempty" yaml:"heartbeat_stale,omitempty"`
	HeartbeatOverdue       bool                              `json:"heartbeat_overdue" yaml:"heartbeat_overdue"`
	HealthWarning          string                            `json:"health_warning,omitempty" yaml:"health_warning,omitempty"`
}

const (
	capHeartbeatStaleThreshold    = 15 * time.Minute
	defaultCAPHeartbeatInterval   = 5 * time.Minute
	capHeartbeatOverdueMultiplier = 2
)

// NewCAPCmd creates the `zqk agent cap` command group for controlling the kernel CAP gate.
func NewCAPCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapCommandBuilder()
	cmd.AddCommand(NewCAPStartCmd())
	cmd.AddCommand(NewCAPStopCmd())
	cmd.AddCommand(NewCAPStatusCmd())
	cmd.AddCommand(NewCAPWaitCmd())
	return cmd
}

// NewCAPStartCmd creates the `zqk agent cap start` subcommand.
func NewCAPStartCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapStartCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCAPStart)
	return cmd
}

// NewCAPStopCmd creates the `zqk agent cap stop` subcommand.
func NewCAPStopCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapStopCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCAPStop)
	return cmd
}

// NewCAPStatusCmd creates the `zqk agent cap status` subcommand.
func NewCAPStatusCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapStatusCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCAPStatus)
	return cmd
}

func runCAPStart(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	vendor := flags.String(cmd, capFlagVendor)
	agentID := flags.String(cmd, capFlagAgentID)
	sessionID := flags.String(cmd, capFlagSessionID)
	dispatchMode := flags.String(cmd, capFlagDispatchMode)
	permissionMode := flags.String(cmd, capFlagPermissionMode)
	allowedTools := flags.StringSliceTrimmed(cmd, capFlagAllowedTools)
	startedBy := flags.String(cmd, capFlagBy)
	reason := flags.String(cmd, capFlagReason)
	format, err := resolveCAPFormat(cmd, &flags)
	if err != nil {
		return err
	}

	if _, err := community.NormalizeCAPDispatchMode(dispatchMode); err != nil {
		return err
	}

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: proc.ProjectRoot(),
		AgentID:     agentID,
		Vendor:      vendor,
	})
	if err != nil {
		return err
	}

	// Ensure SCH-cap-heartbeat exists and validates cleanly, and re-enable SCH-cap-orchestrator
	// if present, BEFORE arming the CAP gate so cap start is atomic and never leaves
	// cap_gate.json / cap_loop_active armed on failure.
	ctx, sec, sp := procStorageTuple(proc)
	if sp != nil {
		if _, err := scheduler.EnsureCapHeartbeatJob(ctx, sec, sp, proc.ProjectRoot()); err != nil {
			wrapped := errfmt.Newf("failed to ensure %s scheduler job", scheduler.CapHeartbeatJobID).Wrap(err)
			if isStaleCapHeartbeatSpecError(err) {
				return errfmt.Newf("%v; %s", wrapped, capStaleSpecRemediationHint())
			}
			return wrapped
		}
		if _, err := scheduler.EnableCapOrchestratorJobIfPresent(ctx, sec, sp, proc.ProjectRoot()); err != nil {
			return errfmt.Newf("failed to enable %s scheduler job", scheduler.CapOrchestratorJobID).Wrap(err)
		}
	}

	state, err := gov.StartGate(community.CAPGateStartOptions{
		Vendor:         vendor,
		AgentID:        agentID,
		SessionID:      sessionID,
		DispatchMode:   dispatchMode,
		PermissionMode: permissionMode,
		AllowedTools:   allowedTools,
		StartedBy:      startedBy,
		Reason:         reason,
	})
	if err != nil {
		return err
	}

	return renderCAPGateOutput(cmd, format, state, func(w io.Writer) error {
		return renderCAPGateText(w, "CAP gate started", state)
	})
}

func isStaleCapHeartbeatSpecError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "job_type") ||
		strings.Contains(msg, "cap_heartbeat") ||
		strings.Contains(msg, "invalid value")
}

func capStaleSpecRemediationHint() string {
	return fmt.Sprintf(
		"run '%s' (or '%s') to refresh stale project-local %s from this %s binary",
		paths.CLIInvocation("system sync-specs"),
		paths.CLIInvocation("system agent-onboard"),
		paths.ProcessInternalDir,
		paths.CLICommandName,
	)
}

func runCAPStop(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	stoppedBy := flags.String(cmd, capFlagBy)
	reason := flags.String(cmd, capFlagReason)
	operatorEngaged := flags.Bool(cmd, capFlagOperatorEngaged)
	format, err := resolveCAPFormat(cmd, &flags)
	if err != nil {
		return err
	}

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: proc.ProjectRoot(),
	})
	if err != nil {
		return err
	}
	state, err := gov.StopGate(community.CAPGateStopOptions{
		StoppedBy:       stoppedBy,
		Reason:          reason,
		OperatorEngaged: operatorEngaged,
	})
	if err != nil {
		return err
	}

	ctx, sec, sp := procStorageTuple(proc)
	if sp != nil {
		if err := scheduler.DisableCapSchedulerJobs(ctx, sec, sp, proc.ProjectRoot()); err != nil {
			return errfmt.Newf("failed to disable CAP scheduler jobs").Wrap(err)
		}
	}

	return renderCAPGateOutput(cmd, format, state, func(w io.Writer) error {
		return renderCAPGateText(w, "CAP gate stopped", state)
	})
}

func runCAPStatus(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	strict := flags.Bool(cmd, capFlagStrict)
	format, err := resolveCAPFormat(cmd, &flags)
	if err != nil {
		return err
	}

	ctx, sec, sp := procStorageTuple(proc)
	payload, err := buildCAPStatusPayload(ctx, sec, sp, proc.ProjectRoot())
	if err != nil {
		return err
	}

	if err := renderCAPGateOutput(cmd, format, payload, func(w io.Writer) error {
		return renderCAPStatusText(w, payload)
	}); err != nil {
		return err
	}

	if strict {
		return evaluateCAPStrictHealth(payload)
	}
	return nil
}

// evaluateCAPStrictHealth enforces the --strict health gate for `zqk agent cap status`.
// Disabled CAP gates pass cleanly; enabled gates fail when the scheduler is stopped,
// the heartbeat is overdue, or the current stage is quarantined.
func evaluateCAPStrictHealth(payload capStatusPayload) error {
	if !payload.Enabled {
		return nil
	}
	var reasons []string
	if !payload.SchedulerRunning {
		reasons = append(reasons, "scheduler_running=false")
	}
	if payload.HeartbeatOverdue {
		reasons = append(reasons, "heartbeat_overdue=true")
	}
	if payload.Quarantined {
		reasons = append(reasons, "quarantined=true")
	}
	if len(reasons) == 0 {
		return nil
	}
	if warn := strings.TrimSpace(payload.HealthWarning); warn != "" {
		return errfmt.Errorf("CAP strict health check failed: %s (%s)", strings.Join(reasons, ", "), warn)
	}
	return errfmt.Errorf("CAP strict health check failed: %s", strings.Join(reasons, ", "))
}

func buildCAPStatusPayload(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider, projectRoot string) (capStatusPayload, error) {
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		return capStatusPayload{}, err
	}
	gate, _, err := gov.LoadGateState()
	if err != nil {
		return capStatusPayload{}, err
	}

	activePlanID := findActiveCAPPlanID(ctx, sec, sp)
	hbJob := scheduler.InspectCapHeartbeatJob(ctx, sec, sp)
	orchJob := scheduler.InspectCapOrchestratorJob(ctx, sec, sp)
	stage := whatsnext.PeekCAPStage(projectRoot)
	stageState := scheduler.InspectCAPStageState(projectRoot, stage)
	stageDriver := scheduler.ResolveCAPStageDriver(hbJob, orchJob)

	lastHB := loadLastCAPHeartbeat(projectRoot)
	schedulerRunning := scheduler.IsSchedulerRunningForRoot(projectRoot)
	now := time.Now().UTC()
	hbStale, healthWarn := evaluateCAPHealth(gate.Enabled, schedulerRunning, lastHB, now)
	lastDiagStart, hasDiagStart := scheduler.LastJobStartedAtFromDiagnostics(projectRoot, scheduler.CapHeartbeatJobID)
	hbOverdue, overdueWarn := evaluateCAPHeartbeatOverdue(gate.Enabled, hbJob, lastHB, lastDiagStart, hasDiagStart, now)
	if hbOverdue && overdueWarn != "" && (healthWarn == "" || schedulerRunning) {
		healthWarn = overdueWarn
	}

	holdReport := scheduler.InspectCAPStageHold(ctx, sp, projectRoot, stage, activePlanID)
	var stageHoldReason, stageHoldRemediation string
	if gate.Enabled {
		stageHoldReason = holdReport.Reason
		stageHoldRemediation = holdReport.Remediation
	}
	if stageHoldReason == "" {
		if hbMap, ok := lastHB.(map[string]any); ok {
			if r, ok := hbMap["stage_hold_reason"].(string); ok {
				stageHoldReason = strings.TrimSpace(r)
			}
		}
	}
	if stageHoldReason == "" && !gate.Enabled {
		stageHoldReason = holdReport.Reason
		stageHoldRemediation = holdReport.Remediation
	}

	payload := capStatusPayload{
		Enabled:              gate.Enabled,
		OperatorEngaged:      gate.OperatorEngaged,
		Vendor:               gate.Vendor,
		AgentID:              gate.AgentID,
		SessionID:            gate.SessionID,
		DispatchMode:         gate.DispatchMode,
		PermissionMode:       gate.PermissionMode,
		AllowedTools:         gate.AllowedTools,
		StartedBy:            gate.StartedBy,
		StoppedBy:            gate.StoppedBy,
		Reason:               gate.Reason,
		UpdatedAt:            gate.UpdatedAt,
		MarkerPresent:        gov.IsActive(),
		ActivePlanID:         activePlanID,
		Stage:                stage,
		StageDriver:          stageDriver,
		StageHoldReason:      stageHoldReason,
		StageHoldRemediation: stageHoldRemediation,
		StageNote:            holdReport.PinnedNote,
		Attempts:             stageState.Attempts,
		Quarantined:          stageState.Quarantined,
		LastHeartbeat:        lastHB,
		SchedulerRunning:     schedulerRunning,
		HeartbeatStale:       hbStale,
		HeartbeatOverdue:     hbOverdue,
		HealthWarning:        healthWarn,
	}
	if lastAdv, ok := whatsnext.LastCapAdvanceJournalEntry(projectRoot); ok {
		payload.LastAdvance = &lastAdv
	}
	if hbJob.Present {
		payload.HeartbeatJobID = hbJob.ID
		payload.HeartbeatJobEnabled = hbJob.Enabled
		payload.HeartbeatJobSchedule = hbJob.ScheduleExpr
	}
	if orchJob.Present {
		payload.OrchestratorJobID = orchJob.ID
		payload.OrchestratorJobEnabled = orchJob.Enabled
	}
	return payload, nil
}

func findActiveCAPPlanID(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) string {
	if sp == nil {
		return ""
	}
	for _, planStatus := range []string{objects.ObjectStatusInProgress, objects.ObjectStatusActive} {
		res, err := sp.List(ctx, sec, nil, storage.ListFilter{
			Kind: objects.KindPriorityPlan,
			Filters: map[string]any{
				objects.FieldKeyStatus: planStatus,
			},
		})
		if err != nil || len(res.Objects) == 0 {
			continue
		}
		if id, _ := res.Objects[0][objects.FieldKeyID].(string); strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func loadLastCAPHeartbeat(projectRoot string) any {
	hbPath := filepath.Join(projectRoot, paths.ProjectDataDir, "state", community.CAPHeartbeatLastFileName)
	data, err := fileutil.ReadFile(hbPath)
	if err != nil {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil
	}
	return parsed
}

// evaluateCAPHealth reports whether an armed CAP gate has a stopped scheduler or stale heartbeat (#1503).
func evaluateCAPHealth(enabled, schedulerRunning bool, lastHeartbeat any, now time.Time) (stale bool, warning string) {
	if !enabled {
		return false, ""
	}
	if !schedulerRunning {
		return true, fmt.Sprintf("CAP gate is armed but scheduler daemon is not running; run '%s' to restore autonomous heartbeats", paths.CLIUsage("daemon recycle"))
	}
	hbMap, ok := lastHeartbeat.(map[string]any)
	if !ok {
		return false, ""
	}
	tsRaw, _ := hbMap["timestamp"].(string)
	if strings.TrimSpace(tsRaw) == "" {
		return false, ""
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(tsRaw))
	if err != nil {
		return false, ""
	}
	age := now.Sub(ts)
	if age > capHeartbeatStaleThreshold {
		return true, fmt.Sprintf("CAP heartbeat is stale (last beat %s ago); inspect daemons with '%s'", age.Round(time.Second), paths.CLIUsage("daemon status"))
	}
	return false, ""
}

// evaluateCAPHeartbeatOverdue reports whether an armed CAP gate's heartbeat has missed more
// than 2 schedule intervals based on the latest start/run timestamp or a stale next_run_at (#1611).
func evaluateCAPHeartbeatOverdue(
	enabled bool,
	hbJob scheduler.CAPHeartbeatJobInfo,
	lastHeartbeat any,
	lastDiagStart time.Time,
	hasDiagStart bool,
	now time.Time,
) (overdue bool, warning string) {
	if !enabled {
		return false, ""
	}
	interval := defaultCAPHeartbeatInterval
	if strings.TrimSpace(hbJob.ScheduleExpr) != "" {
		if d, ok := scheduler.EstimateCronScheduleInterval(hbJob.ScheduleExpr); ok && d > 0 {
			interval = d
		}
	}
	threshold := capHeartbeatOverdueMultiplier * interval

	var latestStart time.Time
	if hasDiagStart && !lastDiagStart.IsZero() {
		latestStart = lastDiagStart.UTC()
	}
	if ts, ok := parseCAPStatusTimestamp(hbJob.LastRunAt); ok && ts.After(latestStart) {
		latestStart = ts
	}
	if hbMap, ok := lastHeartbeat.(map[string]any); ok {
		if tsRaw, _ := hbMap["timestamp"].(string); strings.TrimSpace(tsRaw) != "" {
			if ts, ok := parseCAPStatusTimestamp(tsRaw); ok && ts.After(latestStart) {
				latestStart = ts
			}
		}
	}

	if !latestStart.IsZero() {
		age := now.Sub(latestStart)
		if age > threshold {
			return true, fmt.Sprintf(
				"CAP heartbeat is overdue (last start %s ago, threshold %s); run '%s' or '%s' to re-arm",
				age.Round(time.Second),
				threshold.Round(time.Second),
				paths.CLIUsage("agent cap start"),
				paths.CLIUsage("daemon recycle"),
			)
		}
	}

	if nextRun, ok := parseCAPStatusTimestamp(hbJob.NextRunAt); ok {
		overdueBy := now.Sub(nextRun)
		if overdueBy > threshold {
			return true, fmt.Sprintf(
				"CAP heartbeat is overdue (next_run_at %s is %s in the past, threshold %s); run '%s' or '%s' to re-arm",
				hbJob.NextRunAt,
				overdueBy.Round(time.Second),
				threshold.Round(time.Second),
				paths.CLIUsage("agent cap start"),
				paths.CLIUsage("daemon recycle"),
			)
		}
	}

	return false, ""
}

func parseCAPStatusTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts.UTC(), true
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts.UTC(), true
	}
	return time.Time{}, false
}

func resolveCAPFormat(cmd *cobra.Command, flags *clipkg.FlagBag) (string, error) {
	format := flags.String(cmd, capFlagFormat)
	if err := flags.Err(); err != nil {
		return "", err
	}
	if err := validateCAPFormat(format); err != nil {
		return "", err
	}
	return format, nil
}

func validateCAPFormat(formatRaw string) error {
	format := strings.ToLower(strings.TrimSpace(formatRaw))
	switch format {
	case "", capFormatText, capFormatTable, capFormatJSON, capFormatYAML:
		return nil
	default:
		return errfmt.Errorf("unsupported format %q (supported: %s, %s, %s, %s)", formatRaw, capFormatText, capFormatTable, capFormatJSON, capFormatYAML)
	}
}

func renderCAPGateOutput(cmd *cobra.Command, formatRaw string, payload any, textFn func(io.Writer) error) error {
	if err := validateCAPFormat(formatRaw); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	format := strings.ToLower(strings.TrimSpace(formatRaw))
	switch format {
	case "", capFormatText, capFormatTable:
		return textFn(out)
	case capFormatJSON:
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return errfmt.Newf("failed to marshal CAP output as JSON").Wrap(err)
		}
		_, err = out.Write(append(data, '\n'))
		return err
	case capFormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return errfmt.Newf("failed to marshal CAP output as YAML").Wrap(err)
		}
		_, err = out.Write(data)
		return err
	default:
		return errfmt.Errorf("unsupported format %q (supported: %s, %s, %s, %s)", formatRaw, capFormatText, capFormatTable, capFormatJSON, capFormatYAML)
	}
}

func renderCAPGateText(w io.Writer, heading string, state community.CAPGateState) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", heading)
	fmt.Fprintf(&b, "  enabled:          %t\n", state.Enabled)
	fmt.Fprintf(&b, "  operator_engaged: %t\n", state.OperatorEngaged)
	if state.Vendor != "" {
		fmt.Fprintf(&b, "  vendor:           %s\n", state.Vendor)
	}
	if state.AgentID != "" {
		fmt.Fprintf(&b, "  agent_id:         %s\n", state.AgentID)
	}
	if state.SessionID != "" {
		fmt.Fprintf(&b, "  session_id:       %s\n", state.SessionID)
	}
	if state.DispatchMode != "" {
		fmt.Fprintf(&b, "  dispatch_mode:    %s\n", state.DispatchMode)
	}
	if state.PermissionMode != "" {
		fmt.Fprintf(&b, "  permission_mode:  %s\n", state.PermissionMode)
	}
	if len(state.AllowedTools) > 0 {
		fmt.Fprintf(&b, "  allowed_tools:    %s\n", strings.Join(state.AllowedTools, ","))
	}
	if state.StartedBy != "" {
		fmt.Fprintf(&b, "  started_by:       %s\n", state.StartedBy)
	}
	if state.StoppedBy != "" {
		fmt.Fprintf(&b, "  stopped_by:       %s\n", state.StoppedBy)
	}
	if state.Reason != "" {
		fmt.Fprintf(&b, "  reason:           %s\n", state.Reason)
	}
	if state.UpdatedAt != "" {
		fmt.Fprintf(&b, "  updated_at:       %s\n", state.UpdatedAt)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func renderCAPStatusText(w io.Writer, st capStatusPayload) error {
	var b strings.Builder
	fmt.Fprintf(&b, "CAP Gate Status\n")
	fmt.Fprintf(&b, "  enabled:          %t\n", st.Enabled)
	fmt.Fprintf(&b, "  operator_engaged: %t\n", st.OperatorEngaged)
	fmt.Fprintf(&b, "  marker_present:   %t\n", st.MarkerPresent)
	fmt.Fprintf(&b, "  scheduler_running: %t\n", st.SchedulerRunning)
	fmt.Fprintf(&b, "  heartbeat_overdue: %t\n", st.HeartbeatOverdue)
	if st.HeartbeatStale {
		fmt.Fprintf(&b, "  heartbeat_stale:  %t\n", st.HeartbeatStale)
	}
	if st.HealthWarning != "" {
		fmt.Fprintf(&b, "  health_warning:   %s\n", st.HealthWarning)
	}
	if st.Vendor != "" {
		fmt.Fprintf(&b, "  vendor:           %s\n", st.Vendor)
	}
	if st.AgentID != "" {
		fmt.Fprintf(&b, "  agent_id:         %s\n", st.AgentID)
	}
	if st.SessionID != "" {
		fmt.Fprintf(&b, "  session_id:       %s\n", st.SessionID)
	}
	if st.DispatchMode != "" {
		fmt.Fprintf(&b, "  dispatch_mode:    %s\n", st.DispatchMode)
	}
	if st.PermissionMode != "" {
		fmt.Fprintf(&b, "  permission_mode:  %s\n", st.PermissionMode)
	}
	if len(st.AllowedTools) > 0 {
		fmt.Fprintf(&b, "  allowed_tools:    %s\n", strings.Join(st.AllowedTools, ","))
	}
	if st.StartedBy != "" {
		fmt.Fprintf(&b, "  started_by:       %s\n", st.StartedBy)
	}
	if st.StoppedBy != "" {
		fmt.Fprintf(&b, "  stopped_by:       %s\n", st.StoppedBy)
	}
	if st.Reason != "" {
		fmt.Fprintf(&b, "  reason:           %s\n", st.Reason)
	}
	if st.UpdatedAt != "" {
		fmt.Fprintf(&b, "  updated_at:       %s\n", st.UpdatedAt)
	}
	if st.ActivePlanID != "" {
		fmt.Fprintf(&b, "  active_plan_id:   %s\n", st.ActivePlanID)
	}
	if st.Stage != "" {
		fmt.Fprintf(&b, "  stage:            %s\n", st.Stage)
	}
	if st.StageDriver != "" {
		fmt.Fprintf(&b, "  stage_driver:     %s\n", st.StageDriver)
	}
	if st.StageHoldReason != "" {
		fmt.Fprintf(&b, "  stage_hold_reason: %s\n", st.StageHoldReason)
	}
	if st.StageHoldRemediation != "" {
		fmt.Fprintf(&b, "  stage_hold_remediation: %s\n", st.StageHoldRemediation)
	}
	if st.StageNote != "" {
		fmt.Fprintf(&b, "  stage_note:       %s\n", st.StageNote)
	}
	fmt.Fprintf(&b, "  attempts:         %d\n", st.Attempts)
	fmt.Fprintf(&b, "  quarantined:      %t\n", st.Quarantined)
	if st.LastAdvance != nil {
		fmt.Fprintf(&b, "  last_advance:     %s (%s -> %s via %s)\n",
			st.LastAdvance.Timestamp,
			st.LastAdvance.CompletedStage,
			st.LastAdvance.NextStage,
			st.LastAdvance.Source,
		)
	}
	if st.HeartbeatJobID != "" {
		fmt.Fprintf(&b, "  heartbeat_job_id:       %s\n", st.HeartbeatJobID)
		fmt.Fprintf(&b, "  heartbeat_job_enabled:  %t\n", st.HeartbeatJobEnabled)
		if st.HeartbeatJobSchedule != "" {
			fmt.Fprintf(&b, "  heartbeat_job_schedule: %s\n", st.HeartbeatJobSchedule)
		}
	}
	if st.OrchestratorJobID != "" {
		fmt.Fprintf(&b, "  orchestrator_job_id:      %s\n", st.OrchestratorJobID)
		fmt.Fprintf(&b, "  orchestrator_job_enabled: %t\n", st.OrchestratorJobEnabled)
	}
	if st.LastHeartbeat != nil {
		if raw, err := json.Marshal(st.LastHeartbeat); err == nil {
			fmt.Fprintf(&b, "  last_heartbeat:   %s\n", string(raw))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
