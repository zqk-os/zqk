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
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

const (
	capFlagTimeout      = "timeout"
	capFlagPollInterval = "poll-interval"
	capFlagSinceSeq     = "since-seq"

	defaultCAPWaitTimeout      = 10 * time.Minute
	defaultCAPWaitPollInterval = 2 * time.Second

	capWaitEventDispatched    = "dispatched"
	capWaitEventStageAdvanced = "stage_advanced"
	capWaitEventGateDisabled  = "gate_disabled"
	capWaitEventTimeout       = "timeout"

	//nolint:gosec // G101: event source identifier, not a credential.
	capWaitSourceAgentChatChannel = "agent_chat_channel"
	capWaitSourceAdvanceJournal   = "cap_advance_journal"
	capWaitSourceCAPGate          = "cap_gate"
	capWaitSourceTimeout          = "timeout"

	capAdvanceJournalFileName = "cap_advance_journal.jsonl"
	capWakeMessagePrefix      = "CAP heartbeat wake:"
	capWakeSenderOrchestrator = "kernel_orchestrator"
)

// capWaitPayload is the structured response for `zqk agent cap wait`.
type capWaitPayload struct {
	Event          string `json:"event" yaml:"event"`
	Stage          string `json:"stage,omitempty" yaml:"stage,omitempty"`
	CompletedStage string `json:"completed_stage,omitempty" yaml:"completed_stage,omitempty"`
	PlanID         string `json:"plan_id,omitempty" yaml:"plan_id,omitempty"`
	NextStep       string `json:"next_step,omitempty" yaml:"next_step,omitempty"`
	Timestamp      string `json:"timestamp" yaml:"timestamp"`
	Source         string `json:"source" yaml:"source"`
	Message        string `json:"message,omitempty" yaml:"message,omitempty"`
	Seq            int    `json:"seq,omitempty" yaml:"seq,omitempty"`
}

// capWaitOptions configures the vendor-neutral CAP wake waiter.
type capWaitOptions struct {
	ProjectRoot  string
	Timeout      time.Duration
	PollInterval time.Duration
	SinceSeq     int
}

type capWaitReadyHookKey struct{}

// withCAPWaitReadyHook attaches an optional callback invoked by waitForCAPEvent
// immediately after initial chat/journal cursors and gate state are captured.
func withCAPWaitReadyHook(ctx context.Context, onReady func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, capWaitReadyHookKey{}, onReady)
}

func notifyCAPWaitReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(capWaitReadyHookKey{}).(func()); ok && fn != nil {
		fn()
	}
}

// NewCAPWaitCmd creates the `zqk agent cap wait` subcommand.
func NewCAPWaitCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCapWaitCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCAPWait)
	return cmd
}

func runCAPWait(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	// Disconnect the global CLI timeout monitor & idle watchdog because `cap wait`
	// intentionally blocks until a CAP event or its own --timeout expires and exits 0.
	reconnect := cli.DisconnectTimeoutMonitor()
	defer reconnect()

	var flags clipkg.FlagBag
	var timeout time.Duration
	if cmd.Flags().Changed(capFlagTimeout) {
		timeout = flags.Duration(cmd, capFlagTimeout)
	} else {
		timeout = flags.DurationOrDefault(cmd, capFlagTimeout, defaultCAPWaitTimeout)
	}
	pollInterval := flags.DurationOrDefault(cmd, capFlagPollInterval, defaultCAPWaitPollInterval)
	sinceSeq := flags.Int(cmd, capFlagSinceSeq)
	format, err := resolveCAPFormat(cmd, &flags)
	if err != nil {
		return err
	}
	if strings.TrimSpace(format) == "" {
		format = capFormatJSON
	}
	if timeout < 0 {
		return errfmt.Errorf("--%s must be non-negative", capFlagTimeout)
	}
	if pollInterval <= 0 {
		return errfmt.Errorf("--%s must be positive", capFlagPollInterval)
	}
	if sinceSeq < 0 {
		return errfmt.Errorf("--%s must be non-negative", capFlagSinceSeq)
	}

	baseCtx := cmd.Context()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	sigCtx, stopSignals := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	payload, err := waitForCAPEvent(sigCtx, capWaitOptions{
		ProjectRoot:  proc.ProjectRoot(),
		Timeout:      timeout,
		PollInterval: pollInterval,
		SinceSeq:     sinceSeq,
	})
	if err != nil {
		return err
	}

	return renderCAPGateOutput(cmd, format, payload, func(w io.Writer) error {
		return renderCAPWaitText(w, payload)
	})
}

func waitForCAPEvent(ctx context.Context, opts capWaitOptions) (capWaitPayload, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return capWaitPayload{}, errfmt.Errorf("project root is required")
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultCAPWaitPollInterval
	}

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: opts.ProjectRoot,
	})
	if err != nil {
		return capWaitPayload{}, err
	}

	chatPath := resolveCAPWaitChatChannelPath(opts.ProjectRoot)
	journalPath := filepath.Join(opts.ProjectRoot, paths.ProjectDataDir, paths.StateDir, capAdvanceJournalFileName)

	// Record initial cursors at wait invocation time.
	chatCursor := opts.SinceSeq
	if chatCursor == 0 {
		chatCursor = countNonEmptyLines(chatPath)
	}
	journalCursor := countNonEmptyLines(journalPath)

	// Track whether the gate file existed on startup so removing an armed gate also triggers gate_disabled.
	initialGate, gateWasPresent, err := gov.LoadGateState()
	if err == nil && gateWasPresent && !initialGate.Enabled {
		return buildGateDisabledPayload(opts.ProjectRoot, initialGate), nil
	}

	// If --since-seq was explicitly provided, check immediately for already-pending events beyond the cursor.
	if opts.SinceSeq > 0 {
		if payload, ok := pollChatChannelSince(opts.ProjectRoot, chatPath, &chatCursor); ok {
			return payload, nil
		}
	}

	waitCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	ticker := time.NewTicker(opts.PollInterval)
	defer ticker.Stop()

	notifyCAPWaitReady(ctx)

	for {
		select {
		case <-waitCtx.Done():
			return buildTimeoutPayload(opts.ProjectRoot), nil
		case <-ticker.C:
			if payload, ok := pollChatChannelSince(opts.ProjectRoot, chatPath, &chatCursor); ok {
				return payload, nil
			}
			if payload, ok := pollAdvanceJournalSince(opts.ProjectRoot, journalPath, &journalCursor); ok {
				return payload, nil
			}
			if gate, present, gErr := gov.LoadGateState(); gErr == nil {
				if present {
					gateWasPresent = true
				}
				if (present && !gate.Enabled) || (gateWasPresent && !present) {
					return buildGateDisabledPayload(opts.ProjectRoot, gate), nil
				}
			}
		}
	}
}

func resolveCAPWaitChatChannelPath(projectRoot string) string {
	if cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot); err == nil {
		if p := strings.TrimSpace(datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)); p != "" {
			return p
		}
	}
	return datacell.AgentChatChannelEventsJSONLPath(projectRoot)
}

func readNonEmptyLines(path string) []string {
	data, err := fileutil.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	rawLines := strings.Split(string(data), "\n")
	var lines []string
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func countNonEmptyLines(path string) int {
	return len(readNonEmptyLines(path))
}

func readUnseenLines(path string, cursor *int) ([]string, bool) {
	lines := readNonEmptyLines(path)
	if len(lines) < *cursor {
		// File was truncated or rotated; reset cursor so new lines are observed.
		*cursor = 0
	}
	if len(lines) == *cursor {
		return nil, false
	}
	return lines, true
}

func pollChatChannelSince(projectRoot, chatPath string, cursor *int) (capWaitPayload, bool) {
	lines, hasNew := readUnseenLines(chatPath, cursor)
	if !hasNew {
		return capWaitPayload{}, false
	}

	for idx := *cursor; idx < len(lines); idx++ {
		var ev map[string]any
		if err := json.Unmarshal([]byte(lines[idx]), &ev); err != nil {
			continue
		}
		if !isCAPDispatchChatEvent(ev) {
			continue
		}
		*cursor = idx + 1
		return buildDispatchedPayload(projectRoot, ev, idx+1), true
	}

	*cursor = len(lines)
	return capWaitPayload{}, false
}

func pollAdvanceJournalSince(projectRoot, journalPath string, cursor *int) (capWaitPayload, bool) {
	lines, hasNew := readUnseenLines(journalPath, cursor)
	if !hasNew {
		return capWaitPayload{}, false
	}

	for idx := *cursor; idx < len(lines); idx++ {
		var entry whatsnext.CapAdvanceJournalEntry
		if err := json.Unmarshal([]byte(lines[idx]), &entry); err != nil {
			continue
		}
		if strings.TrimSpace(entry.NextStage) == "" {
			continue
		}
		*cursor = idx + 1
		return buildStageAdvancedPayload(projectRoot, entry, idx+1), true
	}

	*cursor = len(lines)
	return capWaitPayload{}, false
}

func isCAPDispatchChatEvent(ev map[string]any) bool {
	if len(ev) == 0 {
		return false
	}
	eventType := strings.ToLower(strings.TrimSpace(capWaitStringField(ev, objects.FieldKeyEventType)))
	eventName := strings.ToLower(strings.TrimSpace(capWaitStringField(ev, "event")))
	sender := strings.ToLower(strings.TrimSpace(capWaitStringField(ev, "sender")))
	taskID := strings.TrimSpace(capWaitStringField(ev, "task_id"))
	msg := strings.TrimSpace(capWaitStringField(ev, "message"))

	switch eventType {
	case "wake", "cap_heartbeat", capWaitEventDispatched:
		return true
	}
	switch eventName {
	case "wake", "cap_heartbeat", capWaitEventDispatched:
		return true
	}
	if sender == capWakeSenderOrchestrator || taskID == scheduler.CapHeartbeatJobID {
		return true
	}
	return strings.HasPrefix(msg, capWakeMessagePrefix)
}

func buildDispatchedPayload(projectRoot string, ev map[string]any, seq int) capWaitPayload {
	msg := strings.TrimSpace(capWaitStringField(ev, "message"))
	ts := strings.TrimSpace(capWaitStringField(ev, "timestamp"))
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}
	planID, nextStep := parseCAPWakeMessage(msg)
	if explicitNext := strings.TrimSpace(capWaitStringField(ev, "next_step")); explicitNext != "" {
		nextStep = explicitNext
	}
	if explicitPlan := strings.TrimSpace(capWaitStringField(ev, "plan_id")); explicitPlan != "" {
		planID = explicitPlan
	}

	stage := strings.TrimSpace(capWaitStringField(ev, "stage"))
	if hb, ok := loadLastCAPHeartbeatEvidence(projectRoot); ok {
		if stage == "" {
			stage = strings.TrimSpace(hb.Stage)
		}
		if planID == "" {
			planID = strings.TrimSpace(hb.PlanID)
		}
		if nextStep == "" {
			nextStep = strings.TrimSpace(hb.NextStep)
		}
	}
	if stage == "" {
		stage = whatsnext.PeekCAPStage(projectRoot)
	}
	if nextStep == "" {
		nextStep = msg
	}

	return capWaitPayload{
		Event:     capWaitEventDispatched,
		Stage:     stage,
		PlanID:    planID,
		NextStep:  nextStep,
		Timestamp: ts,
		Source:    capWaitSourceAgentChatChannel,
		Message:   msg,
		Seq:       seq,
	}
}

func buildStageAdvancedPayload(projectRoot string, entry whatsnext.CapAdvanceJournalEntry, seq int) capWaitPayload {
	ts := strings.TrimSpace(entry.Timestamp)
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}
	src := strings.TrimSpace(entry.Source)
	if src == "" {
		src = capWaitSourceAdvanceJournal
	}
	var planID, nextStep string
	if hb, ok := loadLastCAPHeartbeatEvidence(projectRoot); ok {
		planID = strings.TrimSpace(hb.PlanID)
		nextStep = strings.TrimSpace(hb.NextStep)
	}
	if nextStep == "" {
		nextStep = fmt.Sprintf("advance to %s", strings.TrimSpace(entry.NextStage))
	}
	return capWaitPayload{
		Event:          capWaitEventStageAdvanced,
		Stage:          strings.TrimSpace(entry.NextStage),
		CompletedStage: strings.TrimSpace(entry.CompletedStage),
		PlanID:         planID,
		NextStep:       nextStep,
		Timestamp:      ts,
		Source:         src,
		Seq:            seq,
	}
}

func buildGateDisabledPayload(projectRoot string, gate community.CAPGateState) capWaitPayload {
	ts := strings.TrimSpace(gate.UpdatedAt)
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}
	return capWaitPayload{
		Event:     capWaitEventGateDisabled,
		Stage:     whatsnext.PeekCAPStage(projectRoot),
		NextStep:  strings.TrimSpace(gate.Reason),
		Timestamp: ts,
		Source:    capWaitSourceCAPGate,
	}
}

func buildTimeoutPayload(projectRoot string) capWaitPayload {
	return capWaitPayload{
		Event:     capWaitEventTimeout,
		Stage:     whatsnext.PeekCAPStage(projectRoot),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Source:    capWaitSourceTimeout,
	}
}

func parseCAPWakeMessage(msg string) (planID, nextStep string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return "", ""
	}
	if idx := strings.Index(trimmed, "next="); idx >= 0 {
		nextStep = strings.TrimSpace(trimmed[idx+len("next="):])
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if idx := strings.Index(trimmed, "plan="); idx >= 0 {
		rest := strings.TrimSpace(trimmed[idx+len("plan="):])
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			planID = strings.TrimSpace(fields[0])
		}
	}
	return planID, nextStep
}

func loadLastCAPHeartbeatEvidence(projectRoot string) (scheduler.CAPHeartbeatEvidence, bool) {
	hbPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, community.CAPHeartbeatLastFileName)
	data, err := fileutil.ReadFile(hbPath)
	if err != nil || len(data) == 0 {
		return scheduler.CAPHeartbeatEvidence{}, false
	}
	var ev scheduler.CAPHeartbeatEvidence
	if err := json.Unmarshal(data, &ev); err != nil {
		return scheduler.CAPHeartbeatEvidence{}, false
	}
	return ev, true
}

func capWaitStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func renderCAPWaitText(w io.Writer, payload capWaitPayload) error {
	var b strings.Builder
	fmt.Fprintf(&b, "CAP Wait Event: %s\n", payload.Event)
	if payload.Stage != "" {
		fmt.Fprintf(&b, "  stage:      %s\n", payload.Stage)
	}
	if payload.CompletedStage != "" {
		fmt.Fprintf(&b, "  completed:  %s\n", payload.CompletedStage)
	}
	if payload.PlanID != "" {
		fmt.Fprintf(&b, "  plan_id:    %s\n", payload.PlanID)
	}
	if payload.NextStep != "" {
		fmt.Fprintf(&b, "  next_step:  %s\n", payload.NextStep)
	}
	if payload.Source != "" {
		fmt.Fprintf(&b, "  source:     %s\n", payload.Source)
	}
	if payload.Seq > 0 {
		fmt.Fprintf(&b, "  seq:        %d\n", payload.Seq)
	}
	if payload.Timestamp != "" {
		fmt.Fprintf(&b, "  timestamp:  %s\n", payload.Timestamp)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
