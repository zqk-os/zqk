package agentonboard

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/brand"
)

// HostHookCatalogEntry is a named zqk handler `agent hook add <name>` can install.
type HostHookCatalogEntry struct {
	Name        string `json:"name"`
	Vendor      string `json:"vendor"`
	Event       string `json:"event"`
	Matcher     string `json:"matcher,omitempty"`
	Subcommand  string `json:"subcommand"`
	Description string `json:"description"`
	build       func(projectRoot string) map[string]any
}

// HostHookCatalog returns the named handlers for vendor (all managed hosts when "").
func HostHookCatalog(vendor string) []HostHookCatalogEntry {
	var out []HostHookCatalogEntry
	for _, e := range hostHookCatalog() {
		if vendor == "" || e.Vendor == vendor {
			out = append(out, e)
		}
	}
	return out
}

// LookupHostHookCatalog finds the named handler for vendor.
func LookupHostHookCatalog(vendor, name string) (HostHookCatalogEntry, bool) {
	for _, e := range HostHookCatalog(vendor) {
		if e.Name == name {
			return e, true
		}
	}
	return HostHookCatalogEntry{}, false
}

func hostHookCatalog() []HostHookCatalogEntry {
	return []HostHookCatalogEntry{
		{Name: "session-start", Vendor: HostHookVendorClaudeCode, Event: "SessionStart", Subcommand: "session-start",
			Description: "Inject the kernel boot briefing when a session starts", build: defaultClaudeCodeSessionStartEntry},
		{Name: "pre-subagent", Vendor: HostHookVendorClaudeCode, Event: "PreToolUse", Matcher: "Agent", Subcommand: "pre-subagent",
			Description: "Hydrate task-scoped subagent prompts before the Agent tool runs", build: defaultClaudeCodePreToolUseEntry},
		{Name: "subagent-start", Vendor: HostHookVendorClaudeCode, Event: "SubagentStart", Subcommand: "pre-subagent",
			Description: "Give every subagent standing kernel context", build: defaultClaudeCodeSubagentStartEntry},
		{Name: "pre-edit", Vendor: HostHookVendorClaudeCode, Event: "PreToolUse", Matcher: "Edit|Write|MultiEdit|NotebookEdit", Subcommand: "pre-edit",
			Description: "Block unauthorised edits to protected kernel paths (fail-closed)", build: defaultClaudeCodePreEditEntry},
		{Name: "pre-command", Vendor: HostHookVendorClaudeCode, Event: "PreToolUse", Matcher: "Bash", Subcommand: "pre-command",
			Description: "Enforce search and outbound discipline on shell commands", build: defaultClaudeCodePreCommandEntry},
		{Name: "continuation", Vendor: HostHookVendorClaudeCode, Event: "Stop", Subcommand: "continuation",
			Description: "Continue the autonomous loop when a continuation gate is armed", build: defaultClaudeCodeStopEntry},
		{Name: "pre-subagent", Vendor: HostHookVendorCursor, Event: "preToolUse", Matcher: "Task|Subagent|Agent", Subcommand: "pre-subagent",
			Description: "Hydrate subagent prompts and context before launch", build: defaultCursorPreSubagentEntry},
		{Name: "pre-edit", Vendor: HostHookVendorCursor, Event: "preToolUse", Matcher: "Write|Edit|MultiEdit|StrReplace|NotebookEdit", Subcommand: "pre-edit",
			Description: "Block unauthorised edits to protected kernel paths (fail-closed)", build: defaultCursorPreEditEntry},
		{Name: "pre-command", Vendor: HostHookVendorCursor, Event: "preToolUse", Matcher: "Shell|Bash", Subcommand: "pre-command",
			Description: "Enforce search and outbound discipline on shell commands", build: defaultCursorPreCommandEntry},
		{Name: "subagent-start", Vendor: HostHookVendorGrokBuild, Event: "SubagentStart", Subcommand: "pre-subagent",
			Description: "Give every subagent standing kernel context", build: grokHostHookSubagentStartGroup},
		{Name: "continuation", Vendor: HostHookVendorGrokBuild, Event: "Stop", Subcommand: "continuation",
			Description: "Continue the autonomous loop when a continuation gate is armed", build: grokHostHookContinuationGroup},
	}
}

// handler returns the matcher and handler object this entry installs. Matcher-group
// hosts get the handler inside its group; Cursor's flat entry carries the matcher.
func (e HostHookCatalogEntry) handler(projectRoot string) map[string]any {
	built := e.build(projectRoot)
	if e.Vendor == HostHookVendorCursor {
		return built
	}
	hooks, ok := built["hooks"].([]any)
	if !ok || len(hooks) == 0 {
		return nil
	}
	h, ok := hooks[0].(map[string]any)
	if !ok {
		return nil
	}
	return h
}

// hostHookCatalogMatch maps a configured handler back to its catalogue name.
func hostHookCatalogMatch(vendor, event, command string) (HostHookCatalogEntry, bool) {
	sub := hostHookSubcommand(command)
	if sub == "" {
		return HostHookCatalogEntry{}, false
	}
	for _, e := range HostHookCatalog(vendor) {
		if e.Event == event && e.Subcommand == sub {
			return e, true
		}
	}
	return HostHookCatalogEntry{}, false
}

// hostHookKnownEvents lists the lifecycle events each host fires.
var hostHookKnownEvents = map[string][]string{
	HostHookVendorClaudeCode: {
		"SessionStart", "Setup", "UserPromptSubmit", "UserPromptExpansion", "PreSkillShellCommand",
		"PreToolUse", "PermissionRequest", "PermissionDenied", "PostToolUse", "PostToolUseFailure",
		"PostToolBatch", "Notification", "MessageDisplay", "SubagentStart", "SubagentStop",
		"TaskCreated", "TaskCompleted", "Stop", "StopFailure", "Interrupt", "TeammateIdle",
		"InstructionsLoaded", "ConfigChange", "CwdChanged", "DirectoryAdded", "FileChanged",
		"WorktreeCreate", "WorktreeRemove", "PreCompact", "PostCompact", "PreModelSwitch",
		"PostModelSwitch", "Elicitation", "ElicitationResult", "SessionEnd",
	},
	HostHookVendorCursor: {"sessionStart", "sessionEnd", "preToolUse", "postToolUse", "postToolUseFailure",
		"subagentStart", "subagentStop", "beforeShellExecution", "afterShellExecution", "beforeMCPExecution",
		"afterMCPExecution", "beforeReadFile", "afterFileEdit", "beforeSubmitPrompt", "preCompact", "stop",
		"afterAgentResponse", "afterAgentThought", "beforeTabFileRead", "afterTabFileEdit"},
	HostHookVendorGrokBuild: {"PreToolUse", "PostToolUse", "UserPromptSubmit", "Notification", "Stop",
		"SubagentStart", "SubagentStop", "PreCompact", "SessionStart", "SessionEnd"},
}

// HostHookKnownEvents returns the lifecycle events vendor fires.
func HostHookKnownEvents(vendor string) []string {
	return append([]string(nil), hostHookKnownEvents[vendor]...)
}

func isKnownHostHookEvent(vendor, event string) bool {
	for _, e := range hostHookKnownEvents[vendor] {
		if e == event {
			return true
		}
	}
	return false
}

// grokHostHookCommand resolves the workspace binary the way Grok Build exposes it
// (GROK_WORKSPACE_ROOT, then the Claude-compatible CLAUDE_PROJECT_DIR) with the git
// worktree fallback the Claude Code and Cursor adapters use.
func grokHostHookCommand(projectRoot, preamble, subcommand, hookArgs string) string {
	exe := brand.ExecutableName()
	var prefix string
	root := "."
	if strings.TrimSpace(projectRoot) != "" {
		absRoot := projectRoot
		if resolved, err := filepath.Abs(projectRoot); err == nil {
			absRoot = resolved
		}
		root = filepath.Clean(absRoot)
		if hasShellDoubleQuoteMeta(root) {
			prefix = fmt.Sprintf("ROOT=%s; ", posixSingleQuote(root))
			root = "$ROOT"
		}
	}
	dir := `${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-.}}`
	wtFallback := fmt.Sprintf(
		`if [ ! -x "$BIN" ]; then _GDIR=$(git -C "%s" rev-parse --git-common-dir 2>/dev/null); if [ -n "$_GDIR" ]; then _MAIN=$(cd "%s" && cd "$_GDIR/.." 2>/dev/null && pwd); if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ]; then BIN="$_MAIN/bin/%s"; fi; fi; fi; `,
		dir, dir, exe, exe,
	)
	return fmt.Sprintf(
		`%s%sBIN="${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-%s}}/bin/%s"; %sif [ -x "$BIN" ]; then exec "$BIN" agent hook %s %s; else echo "%s %s advisory hook skipped: project binary not executable at $BIN" >&2; exit 0; fi`,
		prefix, preamble, root, exe, wtFallback, subcommand, hookArgs, exe, subcommand,
	)
}

func grokHostHookGroup(command string, timeout float64) map[string]any {
	return map[string]any{
		"hooks": []any{
			map[string]any{"type": "command", "command": command, "timeout": timeout},
		},
	}
}

// grokHostHookSubagentStartGroup reuses the Claude Code envelope: Grok Build honours
// SubagentStart additionalContext, while its Task tool (spawn_subagent) never matches
// a PreToolUse "Agent" matcher.
func grokHostHookSubagentStartGroup(projectRoot string) map[string]any {
	return grokHostHookGroup(grokHostHookCommand(projectRoot, "", "pre-subagent", "--vendor claude_code"), 30)
}

func grokHostHookContinuationGroup(projectRoot string) map[string]any {
	cmd := grokHostHookCommand(projectRoot, `SEAT="${ZQK_AGENT_ID:-${ZQK_SEAT_ID:-grok-build}}"; `, "continuation",
		`--vendor grok_build --require-gate --agent-id "$SEAT" --max-continuations 500`)
	return grokHostHookGroup(cmd, 45)
}
