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

package community

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// CAPLoopMarkerFileName is the canonical active indicator for autonomous loops.
	CAPLoopMarkerFileName = "cap_loop_active"

	// CAPGateStateFileName is the canonical structured CAP gate state file.
	CAPGateStateFileName = "cap_gate.json"

	// CAPHeartbeatLastFileName is the canonical last CAP heartbeat snapshot file.
	CAPHeartbeatLastFileName = "cap_heartbeat_last.json"

	// CAPDispatchModeAgentFeed routes CAP dispatches through the kernel agent feed.
	CAPDispatchModeAgentFeed = "agent_feed"

	// CAPDispatchModeHeadless routes CAP dispatches to headless execution.
	CAPDispatchModeHeadless = "headless"

	// DefaultCAPGateActor is the default actor attribution for gate transitions.
	DefaultCAPGateActor = "operator"

	// DefaultCAPGateVendor is the vendor-neutral default vendor for kernel CAP gate sessions
	// when the caller does not specify a vendor.
	DefaultCAPGateVendor = "generic"

	// DefaultMarkerStaleThreshold defines when an unrefreshed marker without active plans
	// is considered abandoned or stale.
	DefaultMarkerStaleThreshold = 24 * time.Hour

	capStateDirName               = "state"
	defaultGovernorVendor         = DefaultCAPGateVendor
	operatorEngagedDecisionReason = "Operator engaged; CAP loop yielding to human"
)

// CAPGateState represents the kernel-owned persistent CAP loop gate state
// stored at .zqk/state/cap_gate.json.
type CAPGateState struct {
	Enabled         bool     `json:"enabled"`
	OperatorEngaged bool     `json:"operator_engaged"`
	Vendor          string   `json:"vendor,omitempty"`
	AgentID         string   `json:"agent_id,omitempty"`
	SessionID       string   `json:"session_id,omitempty"`
	DispatchMode    string   `json:"dispatch_mode,omitempty"`
	PermissionMode  string   `json:"permission_mode,omitempty"`
	AllowedTools    []string `json:"allowed_tools,omitempty"`
	StartedBy       string   `json:"started_by,omitempty"`
	StoppedBy       string   `json:"stopped_by,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
}

// CAPGateStartOptions configures enabling the kernel CAP gate.
type CAPGateStartOptions struct {
	Vendor         string
	AgentID        string
	SessionID      string
	DispatchMode   string
	PermissionMode string
	AllowedTools   []string
	StartedBy      string
	Reason         string
}

// CAPGateStopOptions configures disabling the kernel CAP gate.
type CAPGateStopOptions struct {
	StoppedBy       string
	Reason          string
	OperatorEngaged bool
}

// NormalizeCAPDispatchMode validates and normalizes the CAP dispatch mode.
func NormalizeCAPDispatchMode(mode string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "" {
		return CAPDispatchModeAgentFeed, nil
	}
	switch normalized {
	case CAPDispatchModeAgentFeed, CAPDispatchModeHeadless:
		return normalized, nil
	default:
		return "", fmt.Errorf("unsupported CAP dispatch mode %q (supported: %s, %s)", mode, CAPDispatchModeAgentFeed, CAPDispatchModeHeadless)
	}
}

// CAPGovernorOptions configures the CAP loop lifecycle governor.
type CAPGovernorOptions struct {
	ProjectRoot string
	AgentID     string
	Vendor      string
}

// CAPGovernor enforces fail-closed state markers, anti-idle continuation hook execution,
// and zero-idle loop discipline.
type CAPGovernor struct {
	projectRoot string
	agentID     string
	vendor      string
	markerPath  string
	gatePath    string
}

// NewCAPGovernor initializes a new lifecycle governor instance.
func NewCAPGovernor(opts CAPGovernorOptions) (*CAPGovernor, error) {
	if err := strutil.ErrorOnBlank(opts.ProjectRoot, "project root is required for CAP governor"); err != nil {
		return nil, err
	}
	stateDir := filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, capStateDirName)
	marker := filepath.Join(stateDir, CAPLoopMarkerFileName)
	gate := filepath.Join(stateDir, CAPGateStateFileName)
	vendor := strings.TrimSpace(opts.Vendor)
	if vendor == "" {
		vendor = defaultGovernorVendor
	}
	return &CAPGovernor{
		projectRoot: opts.ProjectRoot,
		agentID:     strings.TrimSpace(opts.AgentID),
		vendor:      vendor,
		markerPath:  marker,
		gatePath:    gate,
	}, nil
}

// MarkerPath returns the canonical path to the marker file.
func (g *CAPGovernor) MarkerPath() string {
	return g.markerPath
}

// GateStatePath returns the canonical path to the structured CAP gate state file.
func (g *CAPGovernor) GateStatePath() string {
	return g.gatePath
}

// LoadGateState reads the persisted CAP gate state from disk.
// Returns (zero, false, nil) when the gate state file does not exist.
func (g *CAPGovernor) LoadGateState() (CAPGateState, bool, error) {
	data, err := fileutil.ReadFile(g.gatePath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return CAPGateState{}, false, nil
		}
		return CAPGateState{}, false, fmt.Errorf("failed to read cap gate state: %w", err)
	}
	var state CAPGateState
	if err := json.Unmarshal(data, &state); err != nil {
		return CAPGateState{}, false, fmt.Errorf("failed to parse cap gate state: %w", err)
	}
	return state, true, nil
}

func (g *CAPGovernor) writeGateState(state CAPGateState) error {
	dir := filepath.Dir(g.gatePath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create state dir: %w", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal cap gate state: %w", err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteFile(g.gatePath, data, paths.FilePerm644); err != nil {
		return fmt.Errorf("failed to write cap gate state: %w", err)
	}
	return nil
}

// StartGate enables the kernel CAP gate, clears operator_engaged, persists cap_gate.json,
// and activates the legacy cap_loop_active marker for backward compatibility.
func (g *CAPGovernor) StartGate(opts CAPGateStartOptions) (CAPGateState, error) {
	dispatchMode, err := NormalizeCAPDispatchMode(opts.DispatchMode)
	if err != nil {
		return CAPGateState{}, err
	}
	vendor := strings.TrimSpace(opts.Vendor)
	if vendor == "" {
		vendor = g.vendor
	}
	if vendor == "" {
		vendor = DefaultCAPGateVendor
	}
	agentID := strings.TrimSpace(opts.AgentID)
	if agentID == "" {
		agentID = g.agentID
	}
	startedBy := strings.TrimSpace(opts.StartedBy)
	if startedBy == "" {
		startedBy = DefaultCAPGateActor
	}
	var cleanTools []string
	for _, raw := range opts.AllowedTools {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			cleanTools = append(cleanTools, trimmed)
		}
	}
	state := CAPGateState{
		Enabled:         true,
		OperatorEngaged: false,
		Vendor:          vendor,
		AgentID:         agentID,
		SessionID:       strings.TrimSpace(opts.SessionID),
		DispatchMode:    dispatchMode,
		PermissionMode:  strings.TrimSpace(opts.PermissionMode),
		AllowedTools:    cleanTools,
		StartedBy:       startedBy,
		Reason:          strings.TrimSpace(opts.Reason),
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if err := g.writeGateState(state); err != nil {
		return CAPGateState{}, err
	}
	if err := g.Activate(); err != nil {
		return CAPGateState{}, err
	}
	return state, nil
}

// StopGate disables the kernel CAP gate, persists cap_gate.json, and removes the
// legacy cap_loop_active marker for backward compatibility.
func (g *CAPGovernor) StopGate(opts CAPGateStopOptions) (CAPGateState, error) {
	existing, _, err := g.LoadGateState()
	if err != nil {
		return CAPGateState{}, err
	}
	stoppedBy := strings.TrimSpace(opts.StoppedBy)
	if stoppedBy == "" {
		stoppedBy = DefaultCAPGateActor
	}
	existing.Enabled = false
	existing.OperatorEngaged = opts.OperatorEngaged
	existing.StoppedBy = stoppedBy
	existing.Reason = strings.TrimSpace(opts.Reason)
	existing.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	if err := g.writeGateState(existing); err != nil {
		return CAPGateState{}, err
	}
	if err := g.Deactivate(); err != nil {
		return CAPGateState{}, err
	}
	return existing, nil
}

// SetOperatorEngaged updates operator_engaged on the persisted CAP gate state
// without discarding existing session or vendor metadata.
func (g *CAPGovernor) SetOperatorEngaged(engaged bool, actor, reason string) (CAPGateState, error) {
	state, present, err := g.LoadGateState()
	if err != nil {
		return CAPGateState{}, err
	}
	if !present {
		state = CAPGateState{
			Vendor:  g.vendor,
			AgentID: g.agentID,
		}
	}
	state.OperatorEngaged = engaged
	if trimmedReason := strings.TrimSpace(reason); trimmedReason != "" {
		state.Reason = trimmedReason
	}
	if engaged {
		if trimmedActor := strings.TrimSpace(actor); trimmedActor != "" {
			state.StoppedBy = trimmedActor
		}
	}
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	if err := g.writeGateState(state); err != nil {
		return CAPGateState{}, err
	}
	return state, nil
}

// Activate ensures the cap_loop_active marker is present with valid permissions.
func (g *CAPGovernor) Activate() error {
	dir := filepath.Dir(g.markerPath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create state dir: %w", err)
	}
	payload := fmt.Sprintf("active:pid=%d:agent=%s:ts=%s\n", os.Getpid(), g.agentID, time.Now().UTC().Format(time.RFC3339))
	return fileutil.WriteFile(g.markerPath, []byte(payload), paths.FilePerm644)
}

// Deactivate removes the cap_loop_active marker.
func (g *CAPGovernor) Deactivate() error {
	if err := fileutil.Remove(g.markerPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove cap marker: %w", err)
	}
	return nil
}

// IsActive returns whether the marker file exists on disk.
func (g *CAPGovernor) IsActive() bool {
	info, err := fileutil.Stat(g.markerPath)
	return err == nil && !info.IsDir()
}

// GovernorStatus represents the operational state evaluated by the governor.
type GovernorStatus struct {
	MarkerPresent    bool      `json:"marker_present"`
	MarkerTimestamp  time.Time `json:"marker_timestamp,omitempty"`
	GateEnabled      bool      `json:"gate_enabled,omitempty"`
	OperatorEngaged  bool      `json:"operator_engaged,omitempty"`
	ActivePlanID     string    `json:"active_plan_id,omitempty"`
	ActivePlanTitle  string    `json:"active_plan_title,omitempty"`
	ShouldContinue   bool      `json:"should_continue"`
	DecisionReason   string    `json:"decision_reason"`
	StaleMarkerClean bool      `json:"stale_marker_cleaned"`
}

// Inspect performs an operational audit of marker validity and kernel priority plans.
func (g *CAPGovernor) Inspect(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) (*GovernorStatus, error) {
	status := &GovernorStatus{
		MarkerPresent: g.IsActive(),
	}

	if status.MarkerPresent {
		if fi, err := fileutil.Stat(g.markerPath); err == nil {
			status.MarkerTimestamp = fi.ModTime().UTC()
		}
	}

	gate, gatePresent, err := g.LoadGateState()
	if err != nil {
		return nil, err
	}
	if gatePresent {
		status.GateEnabled = gate.Enabled
		status.OperatorEngaged = gate.OperatorEngaged
	}

	// Check kernel storage for execution-facing priority plans and open backlog items
	openBacklogCount := 0
	if sp != nil {
		for _, planStatus := range []string{objects.ObjectStatusInProgress, objects.ObjectStatusActive} {
			filter := storage.ListFilter{
				Kind: objects.KindPriorityPlan,
				Filters: map[string]any{
					objects.FieldKeyStatus: planStatus,
				},
			}
			res, err := sp.List(ctx, sec, nil, filter)
			if err != nil || len(res.Objects) == 0 {
				continue
			}
			first := res.Objects[0]
			pID, _ := first[objects.FieldKeyID].(string)
			title, _ := first[objects.FieldKeyTitle].(string)
			pID = strings.TrimSpace(pID)
			title = strings.TrimSpace(title)
			if pID == "" {
				continue
			}
			status.ActivePlanID = pID
			status.ActivePlanTitle = title
			break
		}
		if status.ActivePlanID == "" {
			openBacklogCount = countOpenBacklogItems(ctx, sec, sp)
		}
	}

	// Decision Logic:
	// Human operator engagement ALWAYS preempts autonomous continuation.
	if gatePresent && gate.OperatorEngaged {
		status.ShouldContinue = false
		status.DecisionReason = operatorEngagedDecisionReason
		return status, nil
	}

	// If an active priority plan is in flight, continuation is mandatory regardless of marker glitch
	if status.ActivePlanID != "" {
		status.ShouldContinue = true
		status.DecisionReason = fmt.Sprintf("Active priority plan in progress: %s (%s)", status.ActivePlanTitle, status.ActivePlanID)
		if !status.MarkerPresent {
			// Auto-heal missing marker when plan is in progress
			if actErr := g.Activate(); actErr != nil {
				return nil, fmt.Errorf("failed to auto-heal cap marker: %w", actErr)
			}
			status.MarkerPresent = true
		}
		return status, nil
	}

	// If marker is present but NO plan is active/in_progress, inspect age and backlog runway
	if status.MarkerPresent {
		age := time.Since(status.MarkerTimestamp)
		if age > DefaultMarkerStaleThreshold {
			// Stale marker quarantine / cleanup
			if deactErr := g.Deactivate(); deactErr != nil {
				return nil, fmt.Errorf("failed to quarantine stale cap marker: %w", deactErr)
			}
			status.MarkerPresent = false
			status.StaleMarkerClean = true
			status.ShouldContinue = false
			status.DecisionReason = "Stale CAP loop marker quarantined; no active priority plans detected"
			return status, nil
		}
		if sp != nil && openBacklogCount == 0 {
			status.ShouldContinue = false
			status.DecisionReason = "No active priority plan or open backlog items; idle allowable"
			return status, nil
		}
		status.ShouldContinue = true
		status.DecisionReason = "CAP loop marker active; awaiting work allocation"
		return status, nil
	}

	status.ShouldContinue = false
	status.DecisionReason = "No active priority plan or CAP marker present; idle allowable"
	return status, nil
}

func countOpenBacklogItems(ctx context.Context, sec *pkgctx.SecurityContext, sp storage.ObjectStorageProvider) int {
	if sp == nil {
		return 0
	}
	res, err := sp.List(ctx, sec, nil, storage.ListFilter{Kind: objects.KindBacklogItem})
	if err != nil {
		return 0
	}
	count := 0
	for _, obj := range res.Objects {
		st, _ := obj[objects.FieldKeyStatus].(string)
		switch strings.TrimSpace(st) {
		case objects.ObjectStatusPlanned,
			objects.ObjectStatusInProgress,
			objects.ObjectStatusExploring,
			objects.ObjectStatusValidated,
			objects.ObjectStatusOpen,
			objects.ObjectStatusReady:
			count++
		}
	}
	return count
}
