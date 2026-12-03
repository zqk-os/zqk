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

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	capFlagVendor          = "vendor"
	capFlagAgentID         = "agent-id"
	capFlagSessionID       = "session-id"
	capFlagDispatchMode    = "dispatch-mode"
	capFlagBy              = "by"
	capFlagReason          = "reason"
	capFlagOperatorEngaged = "operator-engaged"
	capFlagFormat          = "format"

	capFormatText = "text"
	capFormatJSON = "json"
	capFormatYAML = "yaml"
)

// capStatusPayload is the structured response for `zqk agent cap status`.
type capStatusPayload struct {
	Enabled         bool   `json:"enabled" yaml:"enabled"`
	OperatorEngaged bool   `json:"operator_engaged" yaml:"operator_engaged"`
	Vendor          string `json:"vendor,omitempty" yaml:"vendor,omitempty"`
	AgentID         string `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	SessionID       string `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	DispatchMode    string `json:"dispatch_mode,omitempty" yaml:"dispatch_mode,omitempty"`
	StartedBy       string `json:"started_by,omitempty" yaml:"started_by,omitempty"`
	StoppedBy       string `json:"stopped_by,omitempty" yaml:"stopped_by,omitempty"`
	Reason          string `json:"reason,omitempty" yaml:"reason,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty" yaml:"updated_at,omitempty"`
	MarkerPresent   bool   `json:"marker_present" yaml:"marker_present"`
	ActivePlanID    string `json:"active_plan_id,omitempty" yaml:"active_plan_id,omitempty"`
	LastHeartbeat   any    `json:"last_heartbeat,omitempty" yaml:"last_heartbeat,omitempty"`
}

// NewCAPCmd creates the `zqk agent cap` command group for controlling the kernel CAP gate.
func NewCAPCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapCommandBuilder()
	cmd.AddCommand(NewCAPStartCmd())
	cmd.AddCommand(NewCAPStopCmd())
	cmd.AddCommand(NewCAPStatusCmd())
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
	startedBy := flags.String(cmd, capFlagBy)
	reason := flags.String(cmd, capFlagReason)
	format := flags.String(cmd, capFlagFormat)
	if err := flags.Err(); err != nil {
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
	state, err := gov.StartGate(community.CAPGateStartOptions{
		Vendor:       vendor,
		AgentID:      agentID,
		SessionID:    sessionID,
		DispatchMode: dispatchMode,
		StartedBy:    startedBy,
		Reason:       reason,
	})
	if err != nil {
		return err
	}

	return renderCAPGateOutput(cmd, format, state, func(w io.Writer) error {
		return renderCAPGateText(w, "CAP gate started", state)
	})
}

func runCAPStop(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	stoppedBy := flags.String(cmd, capFlagBy)
	reason := flags.String(cmd, capFlagReason)
	operatorEngaged := flags.Bool(cmd, capFlagOperatorEngaged)
	format := flags.String(cmd, capFlagFormat)
	if err := flags.Err(); err != nil {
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

	return renderCAPGateOutput(cmd, format, state, func(w io.Writer) error {
		return renderCAPGateText(w, "CAP gate stopped", state)
	})
}

func runCAPStatus(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	format := flags.String(cmd, capFlagFormat)
	if err := flags.Err(); err != nil {
		return err
	}

	ctx, sec, sp := procStorageTuple(proc)
	payload, err := buildCAPStatusPayload(ctx, sec, sp, proc.ProjectRoot())
	if err != nil {
		return err
	}

	return renderCAPGateOutput(cmd, format, payload, func(w io.Writer) error {
		return renderCAPStatusText(w, payload)
	})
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

	payload := capStatusPayload{
		Enabled:         gate.Enabled,
		OperatorEngaged: gate.OperatorEngaged,
		Vendor:          gate.Vendor,
		AgentID:         gate.AgentID,
		SessionID:       gate.SessionID,
		DispatchMode:    gate.DispatchMode,
		StartedBy:       gate.StartedBy,
		StoppedBy:       gate.StoppedBy,
		Reason:          gate.Reason,
		UpdatedAt:       gate.UpdatedAt,
		MarkerPresent:   gov.IsActive(),
		ActivePlanID:    activePlanID,
		LastHeartbeat:   loadLastCAPHeartbeat(projectRoot),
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

func renderCAPGateOutput(cmd *cobra.Command, formatRaw string, payload any, textFn func(io.Writer) error) error {
	out := cmd.OutOrStdout()
	format := strings.ToLower(strings.TrimSpace(formatRaw))
	switch format {
	case "", capFormatText:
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
		return errfmt.Errorf("unsupported format %q (supported: %s, %s, %s)", formatRaw, capFormatText, capFormatJSON, capFormatYAML)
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
	if st.LastHeartbeat != nil {
		if raw, err := json.Marshal(st.LastHeartbeat); err == nil {
			fmt.Fprintf(&b, "  last_heartbeat:   %s\n", string(raw))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
