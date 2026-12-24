package primaryorch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Claude Code dispatch modes and CLI defaults.
const (
	// ClaudeDispatchModeAgentFeed delivers wakes to the project's native ZQK agent feed
	// so a seated Claude Code session picks them up on its next hook/turn (default, safe).
	ClaudeDispatchModeAgentFeed = "agent_feed"
	// ClaudeDispatchModeHeadless invokes the Claude Code CLI in non-interactive print mode.
	ClaudeDispatchModeHeadless = "headless"

	// DefaultClaudeBinary is the default Claude Code CLI executable name.
	DefaultClaudeBinary = "claude"

	// DefaultClaudePermissionMode is the fail-safe headless permission posture when unset.
	DefaultClaudePermissionMode = "plan"

	claudeFlagPrint          = "-p"
	claudeFlagResume         = "--resume"
	claudeFlagContinue       = "--continue"
	claudeFlagPermissionMode = "--permission-mode"
	claudeFlagAllowedTools   = "--allowedTools"

	claudeForbiddenBypassMode = "bypasspermissions"
	claudeForbiddenSkipPerms  = "dangerously-skip-permissions"

	claudeDeliveredAgentFeedPrefix = "claude_code:agent_feed:"
	claudeDeliveredResumePrefix    = "claude_code:headless:resume:"
	claudeDeliveredContinueTarget  = "claude_code:headless:continue"

	// Canonical agent feed JSONL wire constants (mirrored from pkg/agentfeed to
	// avoid the primaryorch -> agentfeed -> agentclaim -> storage -> primaryorch cycle).
	claudeFeedKernelAgentID = "kernel"
	claudeFeedEventTypeWake = "wake"
	claudeFeedFieldEventID  = "event_id"
	claudeFeedFieldToAgent  = "to_agent_id"
	claudeFeedFieldFeedID   = "feed_id"
	claudeFeedFieldSender   = "sender"
	claudeFeedFieldMessage  = "message"
	claudeFeedFieldTime     = "timestamp"
)

// ClaudeCommandRunner executes a Claude Code CLI invocation for headless wakes.
type ClaudeCommandRunner func(ctx context.Context, projectRoot, binary string, args []string) ([]byte, error)

// ClaudeCodeAdapter wakes a seated Claude Code orchestrator via the ZQK native
// agent feed (default) or headless CLI execution.
type ClaudeCodeAdapter struct {
	// Runner overrides the default execwrap command runner (used in tests).
	Runner ClaudeCommandRunner
}

// Name returns the canonical adapter identifier.
func (ClaudeCodeAdapter) Name() string { return AdapterClaudeCode }

// Wake dispatches a wake request to the configured Claude Code transport.
func (a ClaudeCodeAdapter) Wake(ctx context.Context, projectRoot string, b Binding, req WakeRequest) (WakeResult, error) {
	if _, _, err := validateClaudePermissionPosture(b.PermissionMode, b.AllowedTools, false); err != nil {
		return WakeResult{}, err
	}

	mode := strings.ToLower(strings.TrimSpace(b.DispatchMode))
	if mode == "" {
		mode = ClaudeDispatchModeAgentFeed
	}

	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		msg = ComposeWakeMessage(req)
	}

	switch mode {
	case ClaudeDispatchModeAgentFeed:
		return a.wakeViaAgentFeed(projectRoot, b, msg)
	case ClaudeDispatchModeHeadless:
		return a.wakeHeadless(ctx, projectRoot, b, msg)
	default:
		return WakeResult{}, errfmt.Errorf(
			"primaryorch: claude_code adapter: invalid dispatch_mode %q (want %s|%s)",
			b.DispatchMode,
			ClaudeDispatchModeAgentFeed,
			ClaudeDispatchModeHeadless,
		)
	}
}

func (ClaudeCodeAdapter) wakeViaAgentFeed(projectRoot string, b Binding, msg string) (WakeResult, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return WakeResult{}, errfmt.Errorf("primaryorch: claude_code agent_feed requires project root")
	}
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code agent_feed config").Wrap(err)
	}

	eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	if err := fileutil.EnsureDir(filepath.Dir(eventPath)); err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code agent_feed mkdir").Wrap(err)
	}

	eventID, err := newClaudeWakeEventID()
	if err != nil {
		return WakeResult{}, err
	}
	event := map[string]any{
		claudeFeedFieldTime:       time.Now().UTC().Format(time.RFC3339),
		claudeFeedFieldSender:     wakeEventSender,
		objects.FieldKeyAgentID:   claudeFeedKernelAgentID,
		objects.FieldKeySessionID: strings.TrimSpace(b.SessionID),
		claudeFeedFieldMessage:    msg,
		claudeFeedFieldEventID:    eventID,
		objects.FieldKeyEventType: claudeFeedEventTypeWake,
	}
	if to := strings.TrimSpace(b.AgentID); to != "" {
		event[claudeFeedFieldToAgent] = to
	}
	if csv := strings.TrimSpace(cfg.ContractSchemaVersion); csv != "" {
		event[objects.FieldKeyContractSchemaVersion] = csv
	}
	if fid := strings.TrimSpace(cfg.FeedID); fid != "" {
		event[claudeFeedFieldFeedID] = fid
	}

	raw, err := json.Marshal(event)
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code agent_feed marshal").Wrap(err)
	}

	f, err := fileutil.OpenAppend(eventPath)
	if err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code agent_feed open").Wrap(err)
	}
	defer f.Close()

	if _, err := f.Write(append(raw, '\n')); err != nil {
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code agent_feed write").Wrap(err)
	}

	return WakeResult{
		AgentID:     b.AgentID,
		Adapter:     AdapterClaudeCode,
		DeliveredTo: claudeDeliveredAgentFeedPrefix + eventPath,
	}, nil
}

func newClaudeWakeEventID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errfmt.Newf("primaryorch: claude_code event id entropy").Wrap(err)
	}
	return fmt.Sprintf("AFE-%d-%s", time.Now().UTC().UnixNano(), hex.EncodeToString(b[:])), nil
}

func (a ClaudeCodeAdapter) wakeHeadless(ctx context.Context, projectRoot string, b Binding, msg string) (WakeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	permMode, tools, err := validateClaudePermissionPosture(b.PermissionMode, b.AllowedTools, true)
	if err != nil {
		return WakeResult{}, err
	}
	if strings.HasPrefix(permMode, "-") {
		return WakeResult{}, errfmt.Errorf("primaryorch: claude_code adapter: invalid permission_mode %q (must not start with '-')", permMode)
	}

	binary := strings.TrimSpace(b.Binary)
	if binary == "" {
		binary = DefaultClaudeBinary
	}

	sessionID := strings.TrimSpace(b.SessionID)
	if strings.HasPrefix(sessionID, "-") {
		return WakeResult{}, errfmt.Errorf("primaryorch: claude_code adapter: invalid session_id %q (must not start with '-')", sessionID)
	}
	var args []string
	deliveredTo := claudeDeliveredContinueTarget
	if sessionID != "" {
		args = []string{claudeFlagPrint, claudeFlagPermissionMode, permMode}
		if len(tools) > 0 {
			args = append(args, claudeFlagAllowedTools, strings.Join(tools, ","))
		}
		args = append(args, claudeFlagResume, sessionID, msg)
		deliveredTo = claudeDeliveredResumePrefix + sessionID
	} else {
		args = []string{claudeFlagContinue, claudeFlagPrint, claudeFlagPermissionMode, permMode}
		if len(tools) > 0 {
			args = append(args, claudeFlagAllowedTools, strings.Join(tools, ","))
		}
		args = append(args, msg)
	}

	runner := a.Runner
	if runner == nil {
		runner = defaultClaudeCommandRunner
	}

	out, err := runner(ctx, projectRoot, binary, args)
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if trimmed != "" {
			return WakeResult{}, errfmt.Newf("primaryorch: claude_code headless %s failed: %s", binary, trimmed).Wrap(err)
		}
		return WakeResult{}, errfmt.Newf("primaryorch: claude_code headless %s failed", binary).Wrap(err)
	}

	return WakeResult{
		AgentID:           b.AgentID,
		Adapter:           AdapterClaudeCode,
		DeliveredTo:       deliveredTo,
		PermissionPosture: formatClaudePermissionPosture(permMode, tools),
	}, nil
}

func validateClaudePermissionPosture(rawMode string, rawTools []string, applyDefault bool) (string, []string, error) {
	mode := strings.TrimSpace(rawMode)
	if isForbiddenClaudePermissionToken(mode) {
		return "", nil, errfmt.Errorf("primaryorch: claude_code adapter: refusing unsafe permission_mode %q (permission bypass is prohibited; fail-closed)", rawMode)
	}
	if mode == "" && applyDefault {
		mode = DefaultClaudePermissionMode
	}

	var cleanTools []string
	for _, entry := range rawTools {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if isForbiddenClaudePermissionToken(trimmed) {
			return "", nil, errfmt.Errorf("primaryorch: claude_code adapter: refusing unsafe allowed_tools entry %q (permission bypass is prohibited; fail-closed)", entry)
		}
		cleanTools = append(cleanTools, trimmed)
	}

	return mode, cleanTools, nil
}

func isForbiddenClaudePermissionToken(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, claudeForbiddenBypassMode) || strings.Contains(lower, claudeForbiddenSkipPerms)
}

func formatClaudePermissionPosture(mode string, tools []string) string {
	posture := "permission_mode=" + mode
	if len(tools) > 0 {
		posture += ";allowed_tools=" + strings.Join(tools, ",")
	}
	return posture
}

func defaultClaudeCommandRunner(ctx context.Context, projectRoot, binary string, args []string) ([]byte, error) {
	cmd := execwrap.CommandContext(ctx, binary, args...)
	if strings.TrimSpace(projectRoot) != "" {
		cmd.Dir = projectRoot
	}
	return cmd.CombinedOutput()
}
